package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OpenList (AList v3 兼容) API 客户端
type Client struct {
	base  string
	token string
	hc    *http.Client // 普通请求
	up    *http.Client // 上传专用, 无超时(大文件)
}

type Storage struct {
	ID        uint   `json:"id"`
	MountPath string `json:"mount_path"`
	Driver    string `json:"driver"`
	Status    string `json:"status"`
}

type FsObj struct {
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

type apiResp struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func NewClient(base string, timeoutSec int) *Client {
	return &Client{
		base: strings.TrimRight(base, "/"),
		hc:   &http.Client{Timeout: time.Duration(timeoutSec) * time.Second},
		up:   &http.Client{Timeout: 0},
	}
}

func (c *Client) do(hc *http.Client, method, path string, body any, headers map[string]string) (*apiResp, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	if c.token != "" {
		req.Header.Set("Authorization", c.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	debugf("API %s %s", method, path)
	start := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	debugf("API %s %s -> HTTP %d, 耗时 %s", method, path, resp.StatusCode, time.Since(start).Round(time.Millisecond))
	var ar apiResp
	if err := json.Unmarshal(data, &ar); err != nil {
		return nil, fmt.Errorf("%s %s: 无法解析响应: %s", method, path, truncate(string(data), 200))
	}
	if ar.Code != 200 {
		return &ar, fmt.Errorf("%s %s: code=%d msg=%s", method, path, ar.Code, ar.Message)
	}
	return &ar, nil
}

// Login 登录获取 token
func (c *Client) Login(username, password string) error {
	ar, err := c.do(c.hc, http.MethodPost, "/api/auth/login", map[string]string{
		"username": username,
		"password": password,
	}, nil)
	if err != nil {
		return err
	}
	var d struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(ar.Data, &d); err != nil || d.Token == "" {
		return fmt.Errorf("登录响应无 token: %v", err)
	}
	c.token = d.Token
	return nil
}

// Storages 获取全部存储(管理员接口)
func (c *Client) Storages() ([]Storage, error) {
	ar, err := c.do(c.hc, http.MethodGet, "/api/admin/storage/list", nil, nil)
	if err != nil {
		return nil, err
	}
	var d struct {
		Content []Storage `json:"content"`
	}
	if err := json.Unmarshal(ar.Data, &d); err != nil {
		return nil, err
	}
	return d.Content, nil
}

// List 列出目录内容
func (c *Client) List(path string) ([]FsObj, error) {
	ar, err := c.do(c.hc, http.MethodPost, "/api/fs/list", map[string]any{
		"path": path, "page": 1, "per_page": 0, "refresh": false,
	}, nil)
	if err != nil {
		return nil, err
	}
	var d struct {
		Content []FsObj `json:"content"`
	}
	if ar.Data != nil {
		_ = json.Unmarshal(ar.Data, &d)
	}
	return d.Content, nil
}

// Mkdir 创建目录(已存在时 OpenList 一般返回成功/已存在)
func (c *Client) Mkdir(path string) error {
	_, err := c.do(c.hc, http.MethodPost, "/api/fs/mkdir", map[string]string{"path": path}, nil)
	return err
}

// Upload 流式上传文件到 /api/fs/put
func (c *Client) Upload(remotePath string, r io.Reader, size int64) error {
	req, err := http.NewRequest(http.MethodPut, c.base+"/api/fs/put", r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.token)
	req.Header.Set("File-Path", url.PathEscape(remotePath))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.ContentLength = size
	debugf("PUT %s (%s)", remotePath, humanSize(size))
	resp, err := c.up.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var ar apiResp
	if err := json.Unmarshal(data, &ar); err != nil {
		return fmt.Errorf("上传响应解析失败: %s", truncate(string(data), 200))
	}
	if ar.Code != 200 {
		return fmt.Errorf("上传失败: code=%d msg=%s", ar.Code, ar.Message)
	}
	return nil
}

// Remove 删除 dir 下的若干文件/目录
func (c *Client) Remove(dir string, names []string) error {
	_, err := c.do(c.hc, http.MethodPost, "/api/fs/remove", map[string]any{
		"dir": dir, "names": names,
	}, nil)
	return err
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
