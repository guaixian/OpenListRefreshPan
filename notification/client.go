// Package notification 是 NotificationServer 的 Go 客户端 SDK。
//
// 功能：
//   - 自助注册（凭服务端固定注册密钥换取专属 access_key / secret_key）
//   - 首次连接握手获取带有效期的加密通行令牌，自动续期，40101 自动重握手重试
//   - 生产消息（单条/批量）
//   - 拉取待消费消息 / ACK / 历史 / 单查
//   - WebSocket 实时推送监听（自动重连 + 重连前 pull 补齐）
//
// HTTP 部分仅使用标准库；WebSocket 依赖 github.com/gorilla/websocket。
// 可直接拷贝本目录到其他工程使用。
package notification

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// 消息类型。
const (
	TypeTask         = "task"
	TypeNotification = "notification"
	TypeEvent        = "event"
)

// 消息级别（严重程度）：生产者在生产时声明，服务端只校验/存储/透传，
// 消费端自行决定呈现与处置（如 error 弹窗、warning 角标、网关按级别路由渠道）。
const (
	LevelNormal  = "normal"
	LevelWarning = "warning"
	LevelError   = "error"
)

// 客户端类型。
const (
	ClientTypeGateway = "gateway"
	ClientTypeDirect  = "direct"
)

// 消息状态。
const (
	StatusPending   = "pending"
	StatusDelivered = "delivered"
	StatusAcked     = "acked"
	StatusExpired   = "expired"
	StatusFailed    = "failed"
)

// ApiError 服务端返回的业务/HTTP 错误。
type ApiError struct {
	Code       int
	Message    string
	HTTPStatus int
}

func (e *ApiError) Error() string {
	return fmt.Sprintf("notification api error [%d] %s (http %d)", e.Code, e.Message, e.HTTPStatus)
}

// Message 一条任务/通知/事件消息。
type Message struct {
	ID          string          `json:"id"`
	Namespace   string          `json:"namespace"`
	MsgType     string          `json:"msg_type"`
	Level       string          `json:"level"`
	SenderID    string          `json:"sender_id"`
	RecipientID string          `json:"recipient_id"`
	Title       string          `json:"title"`
	Content     string          `json:"content"`
	Payload     json.RawMessage `json:"payload"`
	Priority    int             `json:"priority"`
	Status      string          `json:"status"`
	ExpireAt    *time.Time      `json:"expire_at,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	DeliveredAt *time.Time      `json:"delivered_at,omitempty"`
	AckedAt     *time.Time      `json:"acked_at,omitempty"`
}

// Registration 自助注册返回的凭据信息（secret_key 仅此一次返回，请持久化）。
type Registration struct {
	ClientID   string `json:"client_id"`
	ClientType string `json:"client_type"`
	Name       string `json:"name"`
	Identity   string `json:"identity"`
	Namespace  string `json:"namespace"`
	AccessKey  string `json:"access_key"`
	SecretKey  string `json:"secret_key"`
}

// HandshakeResult 握手结果。
type HandshakeResult struct {
	Token      string `json:"token"`
	TokenType  string `json:"token_type"`
	ExpiresAt  int64  `json:"expires_at"`
	ExpiresIn  int64  `json:"expires_in"`
	ServerTime int64  `json:"server_time"`
	ClientID   string `json:"client_id"`
	ClientType string `json:"client_type"`
	Identity   string `json:"identity"`
	Namespace  string `json:"namespace"`
}

// ProduceInput 生产消息参数。
type ProduceInput struct {
	MsgType         string          `json:"msg_type"`                    // task | notification | event
	Level           string          `json:"level,omitempty"`             // normal | warning | error，默认 normal
	RecipientID     string          `json:"recipient_id"`                // 接收人身份
	SenderID        string          `json:"sender_id,omitempty"`         // 仅 gateway 可指定；direct 固定为自身身份
	Title           string          `json:"title"`
	Content         string          `json:"content"`
	Payload         json.RawMessage `json:"payload,omitempty"`           // 业务扩展字段
	Priority        int             `json:"priority,omitempty"`
	ExpireInSeconds int64           `json:"expire_in_seconds,omitempty"` // 可选，消息有效期
}

// ProduceResult 生产结果。Queued=false 表示实时通道暂不可用，但消息已入库不丢。
type ProduceResult struct {
	Message *Message `json:"message"`
	Queued  bool     `json:"queued"`
}

// HistoryQuery 历史查询参数。
type HistoryQuery struct {
	Status   string
	MsgType  string
	BeforeID string // 分页游标：传上一页最后一条的 id
	Limit    int
}

// HistoryResult 历史查询结果。
type HistoryResult struct {
	Messages   []*Message `json:"messages"`
	Count      int        `json:"count"`
	NextCursor string     `json:"next_cursor"`
}

// Handler 实时消息处理回调。返回 ack=true 表示处理成功，SDK 自动 ACK；
// 返回 false 或 error 则不 ACK，消息下次拉取会再次出现（至少一次语义）。
type Handler func(msg *Message) (ack bool, err error)

// Client NotificationServer 客户端（并发安全）。
type Client struct {
	baseURL   string
	accessKey string
	secretKey string
	http      *http.Client

	mu            sync.Mutex
	token         string
	tokenExpireAt int64
	info          *HandshakeResult
}

// New 使用已有凭据构造客户端（凭据来自管理台注册或此前自助注册保存）。
func New(baseURL, accessKey, secretKey string) *Client {
	return &Client{
		baseURL:   trimSlash(baseURL),
		accessKey: accessKey,
		secretKey: secretKey,
		http:      &http.Client{Timeout: 15 * time.Second},
	}
}

// Register 凭服务端固定注册密钥自助注册，返回已握手的客户端与凭据。
//
// registerKey 见管理台「系统设置」；clientType: gateway | direct；
// identity: direct 必填，gateway 传 ""；namespace: 命名空间（租户隔离），传 "" 为 default。
func Register(baseURL, registerKey, clientType, name, identity, namespace string) (*Client, *Registration, error) {
	body := map[string]string{
		"register_key": registerKey,
		"client_type":  clientType,
		"name":         name,
	}
	if identity != "" {
		body["identity"] = identity
	}
	if namespace != "" {
		body["namespace"] = namespace
	}
	var reg Registration
	if err := doJSON(http.DefaultClient, "POST", trimSlash(baseURL)+"/api/v1/clients/register", "", body, &reg); err != nil {
		return nil, nil, err
	}
	c := New(baseURL, reg.AccessKey, reg.SecretKey)
	if _, err := c.Handshake(); err != nil {
		return nil, nil, fmt.Errorf("register ok but handshake failed: %w", err)
	}
	return c, &reg, nil
}

// AccessKey 当前凭据 access_key。
func (c *Client) AccessKey() string { return c.accessKey }

// SecretKey 当前凭据 secret_key。
func (c *Client) SecretKey() string { return c.secretKey }

// Info 最近一次握手结果（身份/命名空间等）。
func (c *Client) Info() *HandshakeResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.info
}

// ---------------------------------------------------------------------------
// 认证
// ---------------------------------------------------------------------------

func (c *Client) sign(timestamp int64, nonce string) string {
	mac := hmac.New(sha256.New, []byte(c.secretKey))
	fmt.Fprintf(mac, "%s\n%d\n%s", c.accessKey, timestamp, nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

// Handshake 首次连接握手，获取带有效期的加密通行令牌。
func (c *Client) Handshake() (*HandshakeResult, error) {
	ts := time.Now().Unix()
	nonce := randHex(16)
	body := map[string]any{
		"access_key": c.accessKey,
		"timestamp":  ts,
		"nonce":      nonce,
		"sign":       c.sign(ts, nonce),
	}
	var res HandshakeResult
	if err := doJSON(c.http, "POST", c.baseURL+"/api/v1/auth/handshake", "", body, &res); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.token, c.tokenExpireAt, c.info = res.Token, res.ExpiresAt, &res
	c.mu.Unlock()
	return &res, nil
}

// Refresh 滑动续期（令牌仍有效时换新）。
func (c *Client) Refresh() error {
	tok := c.currentToken()
	var res HandshakeResult
	if err := doJSON(c.http, "POST", c.baseURL+"/api/v1/auth/refresh", tok, map[string]any{}, &res); err != nil {
		return err
	}
	c.mu.Lock()
	c.token, c.tokenExpireAt, c.info = res.Token, res.ExpiresAt, &res
	c.mu.Unlock()
	return nil
}

func (c *Client) currentToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

// ensureToken 提前 60 秒续期，避免边界过期。
func (c *Client) ensureToken() (string, error) {
	c.mu.Lock()
	tok, exp := c.token, c.tokenExpireAt
	c.mu.Unlock()
	if tok == "" || time.Now().Unix() > exp-60 {
		if _, err := c.Handshake(); err != nil {
			return "", err
		}
		return c.currentToken(), nil
	}
	return tok, nil
}

// ---------------------------------------------------------------------------
// 消息
// ---------------------------------------------------------------------------

// Produce 生产一条消息。
func (c *Client) Produce(in *ProduceInput) (*ProduceResult, error) {
	var res ProduceResult
	if err := c.doJSONAuth("POST", "/api/v1/messages", in, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ProduceSimple 便捷生产：仅类型/接收人/标题/内容。
func (c *Client) ProduceSimple(msgType, recipientID, title, content string) (*ProduceResult, error) {
	return c.Produce(&ProduceInput{MsgType: msgType, RecipientID: recipientID, Title: title, Content: content})
}

// ProduceBatch 批量生产（<=500 条）。
func (c *Client) ProduceBatch(items []*ProduceInput) ([]*ProduceResult, error) {
	var res []*ProduceResult
	if err := c.doJSONAuth("POST", "/api/v1/messages/batch", items, &res); err != nil {
		return nil, err
	}
	return res, nil
}

// Pull 拉取待消费消息（上线后先调用，补齐离线消息）。
func (c *Client) Pull(limit int) ([]*Message, error) {
	if limit <= 0 {
		limit = 100
	}
	var res struct {
		Messages []*Message `json:"messages"`
		Count    int        `json:"count"`
	}
	if err := c.doJSONAuth("GET", "/api/v1/messages/pull?limit="+strconv.Itoa(limit), nil, &res); err != nil {
		return nil, err
	}
	return res.Messages, nil
}

// Ack 确认消费，返回实际 ack 条数。
func (c *Client) Ack(ids ...string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var res struct {
		Acked int `json:"acked"`
	}
	if err := c.doJSONAuth("POST", "/api/v1/messages/ack", map[string]any{"ids": ids}, &res); err != nil {
		return 0, err
	}
	return res.Acked, nil
}

// History 历史查询（含已 ACK），倒序分页。
func (c *Client) History(q *HistoryQuery) (*HistoryResult, error) {
	params := url.Values{"limit": {"100"}}
	if q != nil {
		if q.Status != "" {
			params.Set("status", q.Status)
		}
		if q.MsgType != "" {
			params.Set("msg_type", q.MsgType)
		}
		if q.BeforeID != "" {
			params.Set("before_id", q.BeforeID)
		}
		if q.Limit > 0 {
			params.Set("limit", strconv.Itoa(q.Limit))
		}
	}
	var res HistoryResult
	if err := c.doJSONAuth("GET", "/api/v1/messages/history?"+params.Encode(), nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Get 查询单条消息。
func (c *Client) Get(id string) (*Message, error) {
	var msg Message
	if err := c.doJSONAuth("GET", "/api/v1/messages/"+id, nil, &msg); err != nil {
		return nil, err
	}
	return &msg, nil
}

// ---------------------------------------------------------------------------
// WebSocket 实时推送
// ---------------------------------------------------------------------------

type wsFrame struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
	Msg  string          `json:"msg,omitempty"`
}

func (c *Client) wsURL(token string) string {
	u := c.baseURL
	if len(u) >= 5 && u[:5] == "https" {
		u = "wss" + u[5:]
	} else if len(u) >= 4 && u[:4] == "http" {
		u = "ws" + u[4:]
	}
	return u + "/ws?token=" + url.QueryEscape(token)
}

// Listen 阻塞式监听实时推送，直到 ctx 取消。
// 断线后自动重连，重连前先用 pull 补齐遗漏消息（去重由调用方按 msg.ID 处理）。
func (c *Client) Listen(ctx context.Context, handler Handler) error {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = c.listenOnce(ctx, handler)
		// 连接断开：先用 HTTP pull 补齐，再重连
		_ = c.catchUp(handler)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

func (c *Client) listenOnce(ctx context.Context, handler Handler) error {
	tok, err := c.ensureToken()
	if err != nil {
		return err
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, c.wsURL(tok), nil)
	if err != nil {
		return err
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var f wsFrame
		if json.Unmarshal(raw, &f) != nil {
			continue
		}
		if f.Type != "message" {
			continue
		}
		var msg Message
		if json.Unmarshal(f.Data, &msg) != nil {
			continue
		}
		ack, herr := handler(&msg)
		if herr == nil && ack {
			_ = conn.WriteJSON(map[string]any{
				"type": "ack",
				"data": map[string]any{"ids": []string{msg.ID}},
			})
		}
	}
}

// catchUp WS 断开后用 HTTP 拉取补齐。
func (c *Client) catchUp(handler Handler) error {
	msgs, err := c.Pull(200)
	if err != nil {
		return err
	}
	var ackIDs []string
	for _, m := range msgs {
		ack, herr := handler(m)
		if herr == nil && ack {
			ackIDs = append(ackIDs, m.ID)
		}
	}
	if len(ackIDs) > 0 {
		_, err = c.Ack(ackIDs...)
	}
	return err
}

// ---------------------------------------------------------------------------
// HTTP 基础
// ---------------------------------------------------------------------------

// doJSONAuth 携带令牌请求；遇 40101（令牌过期）自动重握手并重试一次。
func (c *Client) doJSONAuth(method, path string, body, out any) error {
	tok, err := c.ensureToken()
	if err != nil {
		return err
	}
	err = doJSON(c.http, method, c.baseURL+path, tok, body, out)
	if ae, ok := err.(*ApiError); ok && ae.Code == 40101 {
		if _, herr := c.Handshake(); herr != nil {
			return herr
		}
		return doJSON(c.http, method, c.baseURL+path, c.currentToken(), body, out)
	}
	return err
}

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func doJSON(client *http.Client, method, url, token string, body, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return &ApiError{Code: -1, Message: "invalid response: " + string(raw[:min(len(raw), 200)]), HTTPStatus: resp.StatusCode}
	}
	if env.Code != 0 {
		return &ApiError{Code: env.Code, Message: env.Msg, HTTPStatus: resp.StatusCode}
	}
	if out != nil && len(env.Data) > 0 {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

func trimSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
