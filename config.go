package main

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Config 全部可通过 config.yaml 自行配置
type Config struct {
	Server   string `yaml:"server"`   // OpenList 地址, 如 http://127.0.0.1:5244
	Username string `yaml:"username"` // 账号
	Password string `yaml:"password"` // 密码

	LocalDir string `yaml:"local_dir"` // 本地文件池目录(生成的随机文件放这里)

	StateFile string `yaml:"state_file"` // 上传记录持久化文件(重启后继续随机删除历史文件), 默认 ./state.yaml

	// 随机文件生成规模
	FileCountMin  int `yaml:"file_count_min"`  // 每次生成文件数量下限
	FileCountMax  int `yaml:"file_count_max"`  // 每次生成文件数量上限
	FileSizeMinMB int `yaml:"file_size_min_mb"` // 单文件大小下限(MB, 可为0)
	FileSizeMaxMB int `yaml:"file_size_max_mb"` // 单文件大小上限(MB, 最大 20480 = 20GB)

	// 模拟节奏
	IntervalMinSec int `yaml:"interval_min_sec"` // 每轮动作间隔下限(秒)
	IntervalMaxSec int `yaml:"interval_max_sec"` // 每轮动作间隔上限(秒)

	// 每轮上传数量
	UploadBatchMin int `yaml:"upload_batch_min"`
	UploadBatchMax int `yaml:"upload_batch_max"`

	// 每轮删除概率与数量(模拟真人删文件痕迹)
	DeleteProbability float64 `yaml:"delete_probability"` // 0~1
	DeleteBatchMin    int     `yaml:"delete_batch_min"`
	DeleteBatchMax    int     `yaml:"delete_batch_max"`

	// 触发删除时, 改为删除整个文件夹的概率(只删本程序创建过的文件夹, 图片目录除外)
	DeleteFolderProbability float64 `yaml:"delete_folder_probability"` // 0~1

	// 行为开关
	RegenProbability       float64 `yaml:"regen_probability"`         // 每轮补充生成新文件的概率 0~1
	DeleteLocalAfterUpload bool    `yaml:"delete_local_after_upload"` // 上传后是否删除本地文件
	OneShot                bool    `yaml:"one_shot"`                  // true=只跑一轮后退出; false=持续循环(交给 supervisor 托管)

	HTTPTimeoutSec int `yaml:"http_timeout_sec"` // 普通 API 超时(秒), 上传不限制

	// 日志
	LogLevel string `yaml:"log_level"`  // debug / info / warn / error
	LogFile  string `yaml:"log_file"`   // 日志文件路径, 留空则只输出到控制台
	LogMaxMB int    `yaml:"log_max_mb"` // 日志文件超过该大小则在启动时轮转为 .1, 0=不轮转

	Pictures PicturesConfig `yaml:"pictures"` // 真实图片下载上传(anime-pictures.net)

	Notify NotifyConfig `yaml:"notify"` // NotificationServer 消息通知
}

// NotifyConfig 消息通知配置: 本程序注册为 NotificationServer 的直连(零散服务)客户端,
// 只生产消息, 接收人是 Nowa 服务客户网关的用户(默认 0001)
type NotifyConfig struct {
	Enabled bool   `yaml:"enabled"` // 是否启用通知
	Server  string `yaml:"server"`  // NotificationServer 地址, 如 http://127.0.0.1:8090

	RegisterKey string `yaml:"register_key"` // 服务端固定注册密钥(仅首次注册用一次)
	Name        string `yaml:"name"`         // 客户端显示名
	Identity    string `yaml:"identity"`     // 直连身份标识 [a-zA-Z0-9_.-]
	Namespace   string `yaml:"namespace"`    // 命名空间, Nowa 生态为 nowa
	Recipient   string `yaml:"recipient"`    // 接收人: Nowa 网关用户ID, 默认 0001
	CredsFile   string `yaml:"creds_file"`   // 注册凭据持久化文件(secret_key 只返回一次)

	OnRound   bool `yaml:"on_round"`    // 每轮巡检汇总通知
	OnPicPage bool `yaml:"on_pic_page"` // 每页图片抓取完成通知
	OnError   bool `yaml:"on_error"`    // 异常通知
}

// PicturesConfig 真实图片抓取配置
// 图片来源 anime-pictures.net, 下载的图片上传到云盘一个"固定随机位置", 且永不参与删除
type PicturesConfig struct {
	Enabled bool `yaml:"enabled"` // 是否启用图片抓取

	APIBase  string `yaml:"api_base"`  // 元数据 API, 默认 https://api.anime-pictures.net
	SiteBase string `yaml:"site_base"` // 图片/页面域名, 默认 https://anime-pictures.net
	Proxy    string `yaml:"proxy"`     // 可选代理, 如 http://127.0.0.1:7890 (站点有 Cloudflare 区域限制, 被拦时必填)

	LocalDir  string `yaml:"local_dir"`  // 本地下载暂存目录
	RemoteDir string `yaml:"remote_dir"` // 云盘固定目录; 留空=首次随机生成后写入 state_file 永久固定
	StateFile string `yaml:"state_file"` // 抓取进度与固定位置持久化文件, 默认 ./pics_state.yaml

	StartPage int `yaml:"start_page"` // 起始页码(仅在 state 文件不存在时生效), 默认 0; 之后每次抓完一页自动 +1 并记录

	IntervalMinSec int `yaml:"interval_min_sec"` // 每页抓取间隔下限(秒)
	IntervalMaxSec int `yaml:"interval_max_sec"` // 每页抓取间隔上限(秒)

	SafeOnly  bool `yaml:"safe_only"`  // true=只下载全年龄(erotics=0); false=全部下载(含 NSFW)
	KeepLocal bool `yaml:"keep_local"` // 上传后是否保留本地图片

	DownloadDelayMinSec int `yaml:"download_delay_min_sec"` // 同批内每张图片之间的随机间隔下限(秒), 模拟真人浏览
	DownloadDelayMaxSec int `yaml:"download_delay_max_sec"` // 上限
}

func DefaultConfig() Config {
	return Config{
		Server:   "http://127.0.0.1:5244",
		Username: "admin",
		Password: "123456",

		LocalDir: "./pool",

		StateFile: "./state.yaml",

		FileCountMin:  5,
		FileCountMax:  20,
		FileSizeMinMB: 1,
		FileSizeMaxMB: 2048, // 想 0-20GB 就改成 0 和 20480

		IntervalMinSec: 300,
		IntervalMaxSec: 7200,

		UploadBatchMin: 1,
		UploadBatchMax: 5,

		DeleteProbability: 0.4,
		DeleteBatchMin:    1,
		DeleteBatchMax:    3,

		DeleteFolderProbability: 0.15,

		RegenProbability:       0.3,
		DeleteLocalAfterUpload: false,
		OneShot:                false,

		HTTPTimeoutSec: 60,

		LogLevel: "info",
		LogFile:  "./refresh.log",
		LogMaxMB: 100,

		Pictures: DefaultPicturesConfig(),

		Notify: DefaultNotifyConfig(),
	}
}

func DefaultNotifyConfig() NotifyConfig {
	return NotifyConfig{
		Enabled:   false, // 启用通知就改 true, 并填 register_key
		Server:    "http://127.0.0.1:8090",
		Name:      "RefreshDriveUse网盘保活",
		Identity:  "svc-refreshdriveuse",
		Namespace: "nowa",
		Recipient: "0001",
		CredsFile: "./notify_creds.yaml",
		OnRound:   true,
		OnPicPage: true,
		OnError:   true,
	}
}

// normalizeNotify 老配置文件缺少 notify 段时填充默认值
func normalizeNotify(n *NotifyConfig) {
	def := DefaultNotifyConfig()
	if n.Server == "" {
		n.Server = def.Server
	}
	if n.Name == "" {
		n.Name = def.Name
	}
	if n.Identity == "" {
		n.Identity = def.Identity
	}
	if n.Namespace == "" {
		n.Namespace = def.Namespace
	}
	if n.Recipient == "" {
		n.Recipient = def.Recipient
	}
	if n.CredsFile == "" {
		n.CredsFile = def.CredsFile
	}
}

func DefaultPicturesConfig() PicturesConfig {
	return PicturesConfig{
		Enabled:  false, // 想用图片功能就改成 true
		APIBase:  "https://api.anime-pictures.net",
		SiteBase: "https://anime-pictures.net",

		LocalDir:  "./pics",
		RemoteDir: "", // 留空=首次随机生成并固定
		StateFile: "./pics_state.yaml",

		StartPage: 0,

		IntervalMinSec: 600,
		IntervalMaxSec: 10800,

		SafeOnly:  false, // 默认全部下载; 只要全年龄就改 true
		KeepLocal: false,

		DownloadDelayMinSec: 3,
		DownloadDelayMaxSec: 15,
	}
}

// normalizePictures 老配置文件缺少 pictures 段时填充默认值
func normalizePictures(p *PicturesConfig) {
	def := DefaultPicturesConfig()
	if p.APIBase == "" {
		p.APIBase = def.APIBase
	}
	if p.SiteBase == "" {
		p.SiteBase = def.SiteBase
	}
	if p.LocalDir == "" {
		p.LocalDir = def.LocalDir
	}
	if p.StateFile == "" {
		p.StateFile = def.StateFile
	}
	if p.IntervalMinSec <= 0 {
		p.IntervalMinSec = def.IntervalMinSec
	}
	if p.IntervalMaxSec < p.IntervalMinSec {
		p.IntervalMaxSec = def.IntervalMaxSec
	}
	if p.StartPage < 0 {
		p.StartPage = 0
	}
	if p.DownloadDelayMinSec <= 0 {
		p.DownloadDelayMinSec = def.DownloadDelayMinSec
	}
	if p.DownloadDelayMaxSec < p.DownloadDelayMinSec {
		p.DownloadDelayMaxSec = def.DownloadDelayMaxSec
	}
}

// LoadConfig 读取 YAML 配置; 文件不存在时写入默认配置并返回错误提示用户先修改
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			out, _ := yaml.Marshal(cfg)
			if werr := os.WriteFile(path, out, 0o644); werr != nil {
				return cfg, fmt.Errorf("写入默认配置失败: %w", werr)
			}
			return cfg, fmt.Errorf("已生成默认配置文件 %s ,请按需修改后重新运行", path)
		}
		return cfg, err
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("解析配置文件失败: %w", err)
	}
	normalizePictures(&cfg.Pictures)
	normalizeNotify(&cfg.Notify)
	if cfg.StateFile == "" {
		cfg.StateFile = "./state.yaml"
	}
	if cfg.FileSizeMaxMB > 20480 {
		return cfg, fmt.Errorf("file_size_max_mb 不能超过 20480 (20GB)")
	}
	if cfg.FileSizeMinMB < 0 || cfg.FileSizeMinMB > cfg.FileSizeMaxMB {
		return cfg, fmt.Errorf("file_size_min_mb 必须在 0 与 file_size_max_mb 之间")
	}
	return cfg, nil
}
