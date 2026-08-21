package main

import (
	"fmt"
	"os"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"RefreshDriveUse/notification"
)

// Notifier 消息通知: 注册为 NotificationServer 直连(零散服务)客户端,
// 只生产消息给 Nowa 服务客户网关(默认接收人 0001), 异步队列不阻塞主流程
type Notifier struct {
	cfg *NotifyConfig
	cli *notification.Client
	ch  chan notifyMsg
	done chan struct{}

	mu          sync.Mutex
	lastTryInit time.Time
	closeOnce   sync.Once
}

type notifyMsg struct {
	level   string
	title   string
	content string
}

// 持久化的注册凭据(secret_key 仅注册时返回一次)
type notifyCreds struct {
	ClientID  string `yaml:"client_id"`
	AccessKey string `yaml:"access_key"`
	SecretKey string `yaml:"secret_key"`
	Identity  string `yaml:"identity"`
	Namespace string `yaml:"namespace"`
}

var notify *Notifier // 全局, main 初始化; nil 表示未启用

func NewNotifier(cfg *NotifyConfig) *Notifier {
	n := &Notifier{cfg: cfg, ch: make(chan notifyMsg, 100), done: make(chan struct{})}
	if err := n.initClient(); err != nil {
		warnf("通知初始化失败(将在发送时自动重试): %v", err)
	}
	go n.worker()
	return n
}

// Shutdown 关闭队列并等待剩余消息发送完毕(程序退出前调用, 防丢消息)
func (n *Notifier) Shutdown(timeout time.Duration) {
	if n == nil {
		return
	}
	n.closeOnce.Do(func() { close(n.ch) })
	select {
	case <-n.done:
		debugf("通知队列已清空退出")
	case <-time.After(timeout):
		warnf("通知关闭等待超时, 可能有消息未发出")
	}
}

// initClient 加载凭据或自助注册, 并完成握手
func (n *Notifier) initClient() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cli != nil {
		return nil
	}

	var creds notifyCreds
	if data, err := os.ReadFile(n.cfg.CredsFile); err == nil {
		_ = yaml.Unmarshal(data, &creds)
	}

	if creds.AccessKey == "" || creds.SecretKey == "" {
		// 首次: 凭固定注册密钥自助注册为 direct(零散服务, 只生产)
		if n.cfg.RegisterKey == "" {
			return fmt.Errorf("无凭据且 register_key 为空, 无法注册")
		}
		infof("通知: 首次注册为直连客户端 identity=%s namespace=%s ...", n.cfg.Identity, n.cfg.Namespace)
		cli, reg, err := notification.Register(n.cfg.Server, n.cfg.RegisterKey,
			notification.ClientTypeDirect, n.cfg.Name, n.cfg.Identity, n.cfg.Namespace)
		if err != nil {
			return fmt.Errorf("注册失败: %w", err)
		}
		creds = notifyCreds{
			ClientID: reg.ClientID, AccessKey: reg.AccessKey, SecretKey: reg.SecretKey,
			Identity: reg.Identity, Namespace: reg.Namespace,
		}
		out, _ := yaml.Marshal(creds)
		if err := os.WriteFile(n.cfg.CredsFile, out, 0o600); err != nil {
			warnf("通知凭据持久化失败 %s: %v", n.cfg.CredsFile, err)
		}
		infof("通知: 注册成功 client_id=%s, 凭据已保存到 %s", reg.ClientID, n.cfg.CredsFile)
		n.cli = cli
		return nil
	}

	// 老凭据: 直接构造 + 握手
	cli := notification.New(n.cfg.Server, creds.AccessKey, creds.SecretKey)
	if _, err := cli.Handshake(); err != nil {
		return fmt.Errorf("握手失败: %w", err)
	}
	infof("通知: 已用保存的凭据完成握手 identity=%s namespace=%s", creds.Identity, creds.Namespace)
	n.cli = cli
	return nil
}

// Send 非阻塞投递到发送队列(队列满则丢弃, 绝不影响主流程)
func (n *Notifier) Send(level, title, content string) {
	if n == nil {
		return
	}
	select {
	case n.ch <- notifyMsg{level: level, title: title, content: content}:
	default:
		warnf("通知队列已满, 丢弃: %s", title)
	}
}

func (n *Notifier) worker() {
	defer close(n.done)
	for msg := range n.ch {
		if n.cli == nil {
			// 初始化失败过的, 每 5 分钟允许重试一次
			n.mu.Lock()
			cooldown := time.Since(n.lastTryInit) < 5*time.Minute
			n.mu.Unlock()
			if cooldown {
				continue
			}
			n.mu.Lock()
			n.lastTryInit = time.Now()
			n.mu.Unlock()
			if err := n.initClient(); err != nil {
				warnf("通知重连失败: %v", err)
				continue
			}
		}
		_, err := n.cli.Produce(&notification.ProduceInput{
			MsgType:     notification.TypeNotification,
			Level:       msg.level,
			RecipientID: n.cfg.Recipient, // Nowa 网关用户 0001
			Title:       msg.title,
			Content:     msg.content,
		})
		if err != nil {
			warnf("通知发送失败: %v", err)
			continue
		}
		debugf("通知已发送: [%s] %s", msg.level, msg.title)
	}
}

// ---- 全局便捷接口(带开关) ----

func notifyRound(content string) {
	if notify != nil && notify.cfg.OnRound {
		notify.Send(notification.LevelNormal, "网盘保活巡检", content)
	}
}

func notifyPic(content string) {
	if notify != nil && notify.cfg.OnPicPage {
		notify.Send(notification.LevelNormal, "图片抓取进度", content)
	}
}

func notifyError(content string) {
	if notify != nil && notify.cfg.OnError {
		notify.Send(notification.LevelError, "网盘保活异常", content)
	}
}
