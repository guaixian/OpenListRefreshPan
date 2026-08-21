package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// anime-pictures.net 帖子元数据
type picPost struct {
	ID      int64   `json:"id"`
	Md5     string  `json:"md5"`
	Ext     string  `json:"ext"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Size    int64   `json:"size"`
	Erotics int     `json:"erotics"` // 0=全年龄 1=边缘 2/3=成人
	Status  int     `json:"status"`  // 1=已发布
}

type picListResp struct {
	Posts    []picPost `json:"posts"`
	MaxPages int       `json:"max_pages"`
}

type picDetailResp struct {
	Post struct {
		BigPreview string `json:"big_preview"`
	} `json:"post"`
	FileURL string `json:"file_url"` // 漂亮文件名, 如 927170-1346x1947-tag1-tag2.png
}

// picState 抓取进度持久化: 固定目录 + 下一个待抓取页码
type picState struct {
	RemoteDir string    `yaml:"remote_dir"`
	Page      int       `yaml:"page"` // 下一个待抓取的页码(每抓完一页自动 +1)
	CreatedAt time.Time `yaml:"created_at"`
}

type PicDownloader struct {
	cfg    *PicturesConfig
	client *Client // OpenList 客户端, 与主流程共用
	hc     *http.Client
	sim    *Simulator // 复用 pickStorage / doUpload 之外的能力
}

const picUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36"

func NewPicDownloader(cfg *PicturesConfig, client *Client, sim *Simulator) *PicDownloader {
	// cookiejar: download_image 307 跳转时会种下 kira cookie, oimages 校验收到的 cookie 才放行原图
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Timeout: 5 * time.Minute, Jar: jar}
	if cfg.Proxy != "" {
		if u, err := url.Parse(cfg.Proxy); err == nil {
			hc.Transport = &http.Transport{Proxy: http.ProxyURL(u)}
			infof("图片下载使用代理 %s", cfg.Proxy)
		} else {
			warnf("代理地址解析失败 %s: %v", cfg.Proxy, err)
		}
	}
	return &PicDownloader{cfg: cfg, client: client, hc: hc, sim: sim}
}

func (p *PicDownloader) get(u string) ([]byte, http.Header, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	// 模拟浏览器请求头(对照真实浏览器下载请求, 无加密参数)
	req.Header.Set("User-Agent", picUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Referer", p.cfg.SiteBase+"/")
	req.Header.Set("Cookie", "sitelang=zh-cn")
	req.Header.Set("Priority", "u=0, i")
	req.Header.Set("Sec-Ch-Ua", `"Not=A?Brand";v="99", "Google Chrome";v="151", "Chromium";v="151"`)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "same-site")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	debugf("图片站 GET %s", u)
	start := time.Now()
	resp, err := p.hc.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	debugf("图片站 GET %s -> 200, %s, 耗时 %s", u, humanSize(int64(len(data))), time.Since(start).Round(time.Millisecond))
	return data, resp.Header, err
}

// loadState 读取抓取进度; 第二个返回值表示 state 文件是否存在
func (p *PicDownloader) loadState() (picState, bool) {
	var st picState
	data, err := os.ReadFile(p.cfg.StateFile)
	if err != nil {
		return st, false
	}
	if err := yaml.Unmarshal(data, &st); err != nil {
		warnf("解析 %s 失败(重新开始记录): %v", p.cfg.StateFile, err)
		return picState{}, false
	}
	return st, true
}

func (p *PicDownloader) saveState(st picState) {
	out, _ := yaml.Marshal(st)
	if err := os.WriteFile(p.cfg.StateFile, out, 0o644); err != nil {
		warnf("写入 state 文件失败 %s: %v", p.cfg.StateFile, err)
	}
}

// resolveRemoteDir 确定图片固定目录; 不存在则随机生成并永久固定(写入 state 文件)
// 优先级: 配置文件 remote_dir > state 文件 > 随机生成
func (p *PicDownloader) resolveRemoteDir(st *picState) (string, error) {
	// 1. 配置里显式指定: 确保存在(逐级创建)后直接使用
	if p.cfg.RemoteDir != "" {
		if err := p.mkdirAll(p.cfg.RemoteDir); err != nil {
			return "", err
		}
		return p.cfg.RemoteDir, nil
	}
	// 2. state 文件里已固定
	if st.RemoteDir != "" {
		debugf("从 %s 读取固定图片目录: %s", p.cfg.StateFile, st.RemoteDir)
		return st.RemoteDir, nil
	}
	// 3. 首次: 随机存储 + 随机目录, 创建并持久化
	mount, err := p.sim.pickStorage()
	if err != nil {
		return "", err
	}
	dir := path.Join(mount, RandomFolderName())
	if err := p.client.Mkdir(dir); err != nil {
		return "", fmt.Errorf("创建固定图片目录 %s 失败: %w", dir, err)
	}
	st.RemoteDir = dir
	st.CreatedAt = time.Now()
	p.saveState(*st)
	infof("图片固定目录(首次随机生成, 永久固定, 不参与删除): %s", dir)
	return dir, nil
}

// mkdirAll 逐级创建远端目录(已存在的层忽略错误)
func (p *PicDownloader) mkdirAll(dir string) error {
	dir = path.Clean(dir)
	cur := ""
	for _, seg := range strings.Split(dir, "/") {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		if err := p.client.Mkdir(cur); err != nil {
			debugf("创建目录 %s: %v (可能已存在, 忽略)", cur, err)
		}
	}
	debugf("指定图片目录已就绪: %s", dir)
	return nil
}

// fetchPosts 抓取指定页帖子列表
func (p *PicDownloader) fetchPosts(page int) ([]picPost, error) {
	u := fmt.Sprintf("%s/api/v3/posts?page=%d&order_by=date&ldate=0&lang=zh-CN", p.cfg.APIBase, page)
	data, _, err := p.get(u)
	if err != nil {
		return nil, fmt.Errorf("获取帖子列表失败(page=%d): %w", page, err)
	}
	var lr picListResp
	if err := json.Unmarshal(data, &lr); err != nil {
		return nil, fmt.Errorf("解析帖子列表失败: %w", err)
	}
	debugf("第 %d 页获取到 %d 张候选图片", page, len(lr.Posts))
	return lr.Posts, nil
}

// fetchDetail 获取帖子详情(漂亮文件名 + 大图预览回退地址), 相当于真人打开帖子页
func (p *PicDownloader) fetchDetail(id int64) (*picDetailResp, error) {
	u := fmt.Sprintf("%s/api/v3/posts/%d?lang=zh-CN", p.cfg.APIBase, id)
	data, _, err := p.get(u)
	if err != nil {
		return nil, err
	}
	var dr picDetailResp
	if err := json.Unmarshal(data, &dr); err != nil {
		return nil, err
	}
	return &dr, nil
}

// encodeFileURL 模拟浏览器对 file_url 的编码: 空格转 +, 保留括号
func encodeFileURL(name string) string {
	esc := url.PathEscape(name)
	esc = strings.ReplaceAll(esc, "%20", "+")
	esc = strings.ReplaceAll(esc, "%28", "(")
	esc = strings.ReplaceAll(esc, "%29", ")")
	return esc
}

// downloadImage 多源回退下载一张图片
func (p *PicDownloader) downloadImage(post picPost, det *picDetailResp) (string, []byte, error) {
	name := sanitizeFileName(det.FileURL)
	if name == "" {
		name = fmt.Sprintf("%d%s", post.ID, post.Ext)
	}
	candidates := []string{}
	if det.FileURL != "" {
		// 主源: 真实下载端点 /pictures/download_image/{file_url}
		candidates = append(candidates, fmt.Sprintf("%s/pictures/download_image/%s", p.cfg.APIBase, encodeFileURL(det.FileURL)))
	}
	candidates = append(candidates,
		fmt.Sprintf("%s/pictures/get_image/%d-%s%s", p.cfg.SiteBase, post.ID, post.Md5, post.Ext),
		fmt.Sprintf("%s/pictures/get_image/%d-%s%s", p.cfg.APIBase, post.ID, post.Md5, post.Ext),
	)
	if det.Post.BigPreview != "" {
		candidates = append(candidates, det.Post.BigPreview) // 大图预览(avif)兜底
	}
	var lastErr error
	for _, u := range candidates {
		data, hdr, err := p.get(u)
		if err != nil {
			debugf("图源失败 %s: %v", u, err)
			lastErr = err
			continue
		}
		ct := hdr.Get("Content-Type")
		if !looksLikeImage(data, ct) {
			debugf("图源 %s 返回非图片(Content-Type=%s, %s), 尝试下一源", u, ct, humanSize(int64(len(data))))
			lastErr = fmt.Errorf("%s 返回非图片内容", u)
			continue
		}
		// 兜底 avif 时修正扩展名
		if isAVIF(data) && !strings.HasSuffix(name, ".avif") {
			name = strings.TrimSuffix(name, filepath.Ext(name)) + ".avif"
		}
		return name, data, nil
	}
	return "", nil, fmt.Errorf("所有图源均失败: %w", lastErr)
}

// looksLikeImage 用魔数校验真实图片, 避免把 Cloudflare 挑战页当图片
func looksLikeImage(data []byte, contentType string) bool {
	if strings.Contains(contentType, "text/html") {
		return false
	}
	if len(data) < 12 {
		return false
	}
	switch {
	case data[0] == 0xFF && data[1] == 0xD8: // JPEG
		return true
	case data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G':
		return true
	case data[0] == 'G' && data[1] == 'I' && data[2] == 'F':
		return true
	case string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return true
	case isAVIF(data):
		return true
	}
	return false
}

func isAVIF(data []byte) bool {
	if len(data) < 12 || string(data[4:8]) != "ftyp" {
		return false
	}
	brand := string(data[8:12])
	return brand == "avif" || brand == "avis"
}

// RunOnce 顺序抓取一整页: 抓当前页所有图片(过滤后) -> 页码+1 并记录, 下次接着抓下一页
func (p *PicDownloader) RunOnce() error {
	st, found := p.loadState()
	if !found {
		st.Page = p.cfg.StartPage // 首次运行从 start_page 开始
	}
	remoteDir, err := p.resolveRemoteDir(&st)
	if err != nil {
		return err
	}
	page := st.Page
	posts, err := p.fetchPosts(page)
	if err != nil {
		return err
	}
	if len(posts) == 0 {
		warnf("第 %d 页没有任何图片, 可能已到末页, 重置回第 %d 页", page, p.cfg.StartPage)
		st.Page = p.cfg.StartPage
		p.saveState(st)
		return nil
	}

	// 过滤: 已发布 + 年龄分级
	var ok []picPost
	for _, post := range posts {
		if post.Status != 1 {
			continue
		}
		if p.cfg.SafeOnly && post.Erotics != 0 {
			continue
		}
		ok = append(ok, post)
	}
	if len(ok) == 0 {
		warnf("第 %d 页 %d 张图片均被过滤(safe_only=%v), 跳过本页", page, len(posts), p.cfg.SafeOnly)
		st.Page = page + 1
		p.saveState(st)
		return nil
	}
	infof("===== 抓取第 %d 页: %d 张候选, 过滤后 %d 张全部下载 -> %s (图片不参与删除) =====",
		page, len(posts), len(ok), remoteDir)

	if err := os.MkdirAll(p.cfg.LocalDir, 0o755); err != nil {
		return err
	}
	downloaded := 0
	for i, post := range ok {
		det, err := p.fetchDetail(post.ID)
		if err != nil {
			errorf("获取帖子 %d 详情失败: %v (跳过)", post.ID, err)
			continue
		}
		name, data, err := p.downloadImage(post, det)
		if err != nil {
			errorf("下载图片 %d 失败: %v (跳过)", post.ID, err)
			continue
		}
		localPath := filepath.Join(p.cfg.LocalDir, uniqueName(p.cfg.LocalDir, name))
		if err := os.WriteFile(localPath, data, 0o644); err != nil {
			errorf("保存图片失败 %s: %v (跳过)", localPath, err)
			continue
		}
		infof("[%d/%d] 下载图片 %s (%dx%d, %s)", i+1, len(ok), name, post.Width, post.Height, humanSize(int64(len(data))))

		// 上传到固定目录, track=false: 不进入可删除列表, 图片永不删除
		if err := p.sim.doUpload(LocalFile{Path: localPath, Size: int64(len(data))}, remoteDir, false); err != nil {
			errorf("%v (跳过继续)", err)
		} else {
			downloaded++
		}
		if !p.cfg.KeepLocal {
			if err := os.Remove(localPath); err != nil {
				warnf("删除本地图片失败 %s: %v", localPath, err)
			}
		}

		if i < len(ok)-1 {
			delay := time.Duration(randInt(p.cfg.DownloadDelayMinSec, p.cfg.DownloadDelayMaxSec)) * time.Second
			debugf("模拟真人浏览, %s 后下载下一张", delay)
			time.Sleep(delay)
		}
	}

	// 本页抓完, 记录进度: 页码 +1, 下次(包括重启后)接着抓
	st.RemoteDir = remoteDir
	st.Page = page + 1
	p.saveState(st)
	infof("第 %d 页完成: 成功 %d/%d 张, 已记录进度, 下次从第 %d 页继续", page, downloaded, len(ok), st.Page)
	notifyPic(fmt.Sprintf("第 %d 页完成: 成功 %d/%d 张 -> %s, 下次第 %d 页", page, downloaded, len(ok), remoteDir, st.Page))
	return nil
}

// Run 图片循环: 按随机间隔顺序翻页抓取(每页抓全, 图片永不删除)
func (p *PicDownloader) Run() {
	// 首次稍等片刻再开始, 避免与主流程同时抢带宽
	first := time.Duration(randInt(30, maxInt(60, p.cfg.IntervalMinSec))) * time.Second
	st, _ := p.loadState()
	infof("图片抓取已启用(顺序翻页), 当前进度第 %d 页, 首次抓取将在 %s 后", st.Page, first.Round(time.Second))
	time.Sleep(first)
	for {
		if err := p.RunOnce(); err != nil {
			errorf("图片抓取出错: %v", err)
			notifyError(fmt.Sprintf("图片抓取出错(第 %d 页附近): %v", func() int { s, _ := p.loadState(); return s.Page }(), err))
		}
		wait := time.Duration(randInt(p.cfg.IntervalMinSec, p.cfg.IntervalMaxSec)) * time.Second
		infof("图片休眠 %s, 预计 %s 抓取下一页", wait.Round(time.Second), time.Now().Add(wait).Format("15:04:05"))
		time.Sleep(wait)
	}
}

var badNameChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

func sanitizeFileName(name string) string {
	name = strings.TrimSpace(badNameChars.ReplaceAllString(name, "_"))
	if len(name) > 180 {
		ext := filepath.Ext(name)
		name = name[:180-len(ext)] + ext
	}
	return name
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
