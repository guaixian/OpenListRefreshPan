package main

import (
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// RemoteFile 已上传到远端的文件记录
type RemoteFile struct {
	Dir  string // 所在远端目录
	Name string
}

type Simulator struct {
	cfg      Config
	client   *Client
	mu       sync.Mutex   // 保护 uploaded/folders/stats, 图片与主流程并发
	uploaded []RemoteFile // 已上传的垃圾文件(可删除候选, 持久化到 state.yaml; 图片不入列)
	folders  []string     // 创建过的文件夹(可删除候选, 持久化)
	protected []string    // 受保护目录(图片固定目录等), 永不删除
	stats    Stats
}

// Stats 累计统计
type Stats struct {
	Rounds        int
	UploadedCount int
	UploadedBytes int64
	DeletedCount  int
	GeneratedCnt  int
}

func NewSimulator(cfg Config) *Simulator {
	s := &Simulator{cfg: cfg, client: NewClient(cfg.Server, cfg.HTTPTimeoutSec)}

	// 加载历史上传记录, 重启后也能继续随机删除以前的内容
	st := LoadSimState(cfg.StateFile)
	s.uploaded = st.Files
	s.folders = st.Folders
	if len(st.Files)+len(st.Folders) > 0 {
		infof("已从 %s 恢复历史记录: %d 个文件, %d 个文件夹(将作为后续随机删除候选)",
			cfg.StateFile, len(st.Files), len(st.Folders))
	}

	// 图片固定目录加入保护列表, 任何情况下不删
	if cfg.Pictures.RemoteDir != "" {
		s.protected = append(s.protected, cfg.Pictures.RemoteDir)
	}
	if data, err := os.ReadFile(cfg.Pictures.StateFile); err == nil {
		var ps picState
		if yaml.Unmarshal(data, &ps) == nil && ps.RemoteDir != "" {
			s.protected = append(s.protected, ps.RemoteDir)
		}
	}
	return s
}

// saveState 持久化当前记录
func (s *Simulator) saveState() {
	s.mu.Lock()
	st := SimState{Files: append([]RemoteFile(nil), s.uploaded...), Folders: append([]string(nil), s.folders...)}
	s.mu.Unlock()
	SaveSimState(s.cfg.StateFile, st)
}

// isProtected 目录本身或其任意祖先/后代命中保护列表时禁止删除
func (s *Simulator) isProtected(dir string) bool {
	for _, p := range s.protected {
		if dir == p || strings.HasPrefix(dir, p+"/") || strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

// ensureLogin 登录失败时带重试
func (s *Simulator) ensureLogin() error {
	var err error
	for i := 0; i < 3; i++ {
		debugf("尝试登录 %s (用户 %s), 第 %d 次", s.cfg.Server, s.cfg.Username, i+1)
		if err = s.client.Login(s.cfg.Username, s.cfg.Password); err == nil {
			return nil
		}
		warnf("登录失败(第%d次): %v", i+1, err)
		time.Sleep(time.Duration(5*(i+1)) * time.Second)
	}
	notifyError(fmt.Sprintf("OpenList 连续登录失败: %v", err))
	return fmt.Errorf("登录失败: %w", err)
}

// pickStorage 随机挑一个状态正常的存储
func (s *Simulator) pickStorage() (string, error) {
	storages, err := s.client.Storages()
	if err != nil {
		return "", err
	}
	var ok []Storage
	for _, st := range storages {
		debugf("存储: id=%d mount=%s driver=%s status=%s", st.ID, st.MountPath, st.Driver, st.Status)
		if st.Status == "work" || st.Status == "" {
			ok = append(ok, st)
		}
	}
	if len(ok) == 0 {
		// 管理员接口不可用时退化为根路径
		warnf("未获取到可用存储, 使用根路径 /")
		return "/", nil
	}
	picked := randChoice(ok)
	debugf("共 %d 个可用存储, 随机选中 %s (%s)", len(ok), picked.MountPath, picked.Driver)
	return picked.MountPath, nil
}

// randomRemoteDir 在存储挂载点下随机创建 1~3 层目录, 每层都记录到状态
func (s *Simulator) randomRemoteDir(mount string) (string, error) {
	depth := randInt(1, 3)
	debugf("随机目录深度: %d", depth)
	p := mount
	for i := 0; i < depth; i++ {
		p = path.Join(p, RandomFolderName())
		if err := s.client.Mkdir(p); err != nil {
			return "", fmt.Errorf("创建目录 %s 失败: %w", p, err)
		}
		debugf("已创建目录 %s", p)
		s.mu.Lock()
		s.folders = append(s.folders, p)
		s.mu.Unlock()
	}
	s.saveState()
	return p, nil
}

// doUpload 上传单个文件; track=true 时记录到可删除列表(图片传 false 永不删除)
func (s *Simulator) doUpload(lf LocalFile, remoteDir string, track bool) error {
	name := filepath.Base(lf.Path)
	remotePath := path.Join(remoteDir, name)
	f, err := os.Open(lf.Path)
	if err != nil {
		return err
	}
	defer f.Close()

	infof("上传 %s -> %s (%s)", lf.Path, remotePath, humanSize(lf.Size))
	start := time.Now()
	pr := &progressReader{r: f, total: lf.Size, name: name}
	if err = s.client.Upload(remotePath, pr, lf.Size); err != nil {
		if strings.Contains(err.Error(), "code=401") {
			warnf("token 失效, 重新登录后重试")
			if lerr := s.ensureLogin(); lerr != nil {
				return lerr
			}
			if _, serr := f.Seek(0, io.SeekStart); serr != nil {
				return serr
			}
			pr.sent = 0
			pr.lastPct = -1
			err = s.client.Upload(remotePath, pr, lf.Size)
		}
		if err != nil {
			return fmt.Errorf("上传 %s 失败: %w", name, err)
		}
	}
	cost := time.Since(start)
	speed := float64(lf.Size) / cost.Seconds()
	infof("上传完成 %s, 耗时 %s, 平均速度 %s/s", remotePath, cost.Round(time.Second), humanSize(int64(speed)))
	s.mu.Lock()
	if track {
		s.uploaded = append(s.uploaded, RemoteFile{Dir: remoteDir, Name: name})
	}
	s.stats.UploadedCount++
	s.stats.UploadedBytes += lf.Size
	s.mu.Unlock()
	if track {
		s.saveState() // 记录上传, 供以后随机删除(图片 track=false 不记录)
	}

	if s.cfg.DeleteLocalAfterUpload {
		if err := os.Remove(lf.Path); err != nil {
			warnf("删除本地文件失败 %s: %v", lf.Path, err)
		} else {
			debugf("已删除本地文件 %s", lf.Path)
		}
	}
	return nil
}

// doDelete 随机删除一些已上传文件, 模拟真人清理痕迹(不含图片, 图片未入列)
func (s *Simulator) doDelete() {
	s.mu.Lock()
	if len(s.uploaded) == 0 {
		s.mu.Unlock()
		debugf("无可删除的远端文件, 跳过删除")
		return
	}
	n := randInt(s.cfg.DeleteBatchMin, s.cfg.DeleteBatchMax)
	if n > len(s.uploaded) {
		n = len(s.uploaded)
	}
	debugf("当前远端记录 %d 个文件, 本轮随机删除 %d 个", len(s.uploaded), n)
	rand.Shuffle(len(s.uploaded), func(i, j int) {
		s.uploaded[i], s.uploaded[j] = s.uploaded[j], s.uploaded[i]
	})
	victims := append([]RemoteFile(nil), s.uploaded[:n]...)
	s.uploaded = s.uploaded[n:]
	s.mu.Unlock()

	// 按目录分组删除
	byDir := map[string][]string{}
	for _, v := range victims {
		byDir[v.Dir] = append(byDir[v.Dir], v.Name)
	}
	for dir, names := range byDir {
		// 该目录对应的待删记录(失败时回滚进候选列表)
		var dirVictims []RemoteFile
		for _, v := range victims {
			if v.Dir == dir {
				dirVictims = append(dirVictims, v)
			}
		}
		if s.isProtected(dir) {
			warnf("目录 %s 受保护(图片目录), 跳过删除", dir)
			s.mu.Lock()
			s.uploaded = append(s.uploaded, dirVictims...)
			s.mu.Unlock()
			continue
		}
		if err := s.client.Remove(dir, names); err != nil {
			errorf("删除失败 %s %v: %v (记录保留, 下轮重试)", dir, names, err)
			s.mu.Lock()
			s.uploaded = append(s.uploaded, dirVictims...)
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		s.stats.DeletedCount += len(names)
		s.mu.Unlock()
		infof("已删除 %s 下 %d 个文件: %v", dir, len(names), names)
	}
	s.saveState()
}

// doDeleteFolder 随机删除一个本程序创建过的文件夹(连同里面所有内容), 图片目录受保护
func (s *Simulator) doDeleteFolder() {
	s.mu.Lock()
	var candidates []string
	for _, f := range s.folders {
		if !s.isProtected(f) {
			candidates = append(candidates, f)
		}
	}
	if len(candidates) == 0 {
		s.mu.Unlock()
		debugf("无可删除的文件夹, 跳过")
		return
	}
	dir := randChoice(candidates)
	s.mu.Unlock()

	parent, name := path.Dir(dir), path.Base(dir)
	if err := s.client.Remove(parent, []string{name}); err != nil {
		errorf("删除文件夹失败 %s: %v (记录保留, 下轮重试)", dir, err)
		return
	}
	infof("已删除文件夹 %s (含其中所有内容)", dir)

	// 清理状态: 该文件夹、其子文件夹、其中记录的文件
	s.mu.Lock()
	var folders []string
	for _, f := range s.folders {
		if f != dir && !strings.HasPrefix(f, dir+"/") {
			folders = append(folders, f)
		}
	}
	s.folders = folders
	var files []RemoteFile
	for _, rf := range s.uploaded {
		if rf.Dir != dir && !strings.HasPrefix(rf.Dir, dir+"/") {
			files = append(files, rf)
		}
	}
	s.uploaded = files
	s.stats.DeletedCount++
	s.mu.Unlock()
	s.saveState()
}

// RunOnce 执行一轮: 选存储 -> 建随机目录 -> 上传一批 -> 随机删一些
func (s *Simulator) RunOnce() error {
	mount, err := s.pickStorage()
	if err != nil {
		return err
	}
	remoteDir, err := s.randomRemoteDir(mount)
	if err != nil {
		return err
	}
	infof("本轮存储目录: %s", remoteDir)

	// 准备本地文件池
	pool, err := ListLocalFiles(s.cfg.LocalDir)
	if err != nil {
		return err
	}
	debugf("本地文件池现有 %d 个文件", len(pool))
	if len(pool) == 0 || randFloat() < s.cfg.RegenProbability {
		gen, err := GenerateFiles(s.cfg.LocalDir, s.cfg)
		if err != nil {
			return err
		}
		s.stats.GeneratedCnt += len(gen)
		pool = append(pool, gen...)
	}
	if len(pool) == 0 {
		return fmt.Errorf("本地文件池为空且未生成文件")
	}

	batch := randInt(s.cfg.UploadBatchMin, s.cfg.UploadBatchMax)
	if batch > len(pool) {
		batch = len(pool)
	}
	debugf("本轮随机上传 %d / %d 个文件", batch, len(pool))
	rand.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	for _, lf := range pool[:batch] {
		if err := s.doUpload(lf, remoteDir, true); err != nil {
			errorf("%v (跳过继续)", err)
		}
	}

	roll := randFloat()
	debugf("删除判定: roll=%.2f 阈值=%.2f", roll, s.cfg.DeleteProbability)
	if roll < s.cfg.DeleteProbability {
		// 命中删除后, 再随机决定删文件还是删整个文件夹
		if randFloat() < s.cfg.DeleteFolderProbability {
			s.doDeleteFolder()
		} else {
			s.doDelete()
		}
	}
	return nil
}

// Run 主循环: one_shot 时跑一轮退出, 否则按随机间隔持续运行(交给 supervisor 托管)
func (s *Simulator) Run() error {
	if err := s.ensureLogin(); err != nil {
		return err
	}
	infof("已登录 %s (用户 %s)", s.cfg.Server, s.cfg.Username)

	// 图片抓取: 持续模式起协程, 单次模式同步跑一批(图片永不删除)
	if s.cfg.Pictures.Enabled {
		pic := NewPicDownloader(&s.cfg.Pictures, s.client, s)
		if s.cfg.OneShot {
			infof("单次模式: 同步执行一批图片抓取")
			if err := pic.RunOnce(); err != nil {
				errorf("图片批次出错: %v", err)
			}
		} else {
			go pic.Run()
		}
	}

	for round := 1; ; round++ {
		s.stats.Rounds = round
		infof("===== 第 %d 轮 =====", round)
		if err := s.RunOnce(); err != nil {
			errorf("本轮出错: %v", err)
			notifyError(fmt.Sprintf("第 %d 轮出错: %v", round, err))
		}
		s.mu.Lock()
		summary := fmt.Sprintf("第 %d 轮完成: 生成 %d 个文件, 上传 %d 个(%s), 删除 %d 个, 创建目录 %d 个",
			round, s.stats.GeneratedCnt, s.stats.UploadedCount, humanSize(s.stats.UploadedBytes),
			s.stats.DeletedCount, len(s.folders))
		s.mu.Unlock()
		infof("%s", summary)
		notifyRound(summary)
		if s.cfg.OneShot {
			return nil
		}
		wait := time.Duration(randInt(s.cfg.IntervalMinSec, s.cfg.IntervalMaxSec)) * time.Second
		infof("休眠 %s, 预计 %s 开始下一轮", wait.Round(time.Second), time.Now().Add(wait).Format("15:04:05"))
		time.Sleep(wait)
	}
}

// progressReader 上传进度日志
type progressReader struct {
	r       io.Reader
	total   int64
	sent    int64
	lastPct int
	name    string
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.sent += int64(n)
	if p.total > 0 {
		pct := int(p.sent * 100 / p.total)
		if pct/10 != p.lastPct/10 {
			debugf("  %s 上传进度 %d%%", p.name, pct)
		}
		p.lastPct = pct
	}
	return n, err
}
