package main

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"
)

// LocalFile 本地文件池中的一个文件
type LocalFile struct {
	Path string
	Size int64
}

// GenerateFiles 在 dir 下随机生成 n 个随机大小文件, 返回生成结果
// 内容用 math/rand/v2 的 ChaCha8 快速填充(不需要加密强度), 1MB 缓冲流式写入, 支持 0-20GB
func GenerateFiles(dir string, cfg Config) ([]LocalFile, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	n := randInt(cfg.FileCountMin, cfg.FileCountMax)
	debugf("本轮计划生成 %d 个文件", n)
	out := make([]LocalFile, 0, n)
	for i := 0; i < n; i++ {
		size := randSizeBytes(cfg.FileSizeMinMB, cfg.FileSizeMaxMB)
		name := uniqueName(dir, RandomFileName())
		path := filepath.Join(dir, name)
		start := time.Now()
		if err := writeRandomFile(path, size); err != nil {
			return out, fmt.Errorf("生成 %s 失败: %w", name, err)
		}
		infof("生成文件 %s (%s), 耗时 %s", name, humanSize(size), time.Since(start).Round(time.Millisecond))
		out = append(out, LocalFile{Path: path, Size: size})
	}
	return out, nil
}

func writeRandomFile(path string, size int64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	const chunk = 1 << 20 // 1MB
	buf := make([]byte, chunk)
	remaining := size
	for remaining > 0 {
		n := int64(chunk)
		if remaining < n {
			n = remaining
		}
		fillRandom(buf[:n])
		if _, err := f.Write(buf[:n]); err != nil {
			return err
		}
		remaining -= n
	}
	return f.Sync()
}

// fillRandom 用 ChaCha8 快速填充随机字节
func fillRandom(b []byte) {
	var seed [32]byte
	for i := 0; i < 32; i += 8 {
		binary.LittleEndian.PutUint64(seed[i:], rand.Uint64())
	}
	c := rand.NewChaCha8(seed)
	_, _ = c.Read(b)
}

// uniqueName 避免重名
func uniqueName(dir, name string) string {
	if _, err := os.Stat(filepath.Join(dir, name)); os.IsNotExist(err) {
		return name
	}
	ext := filepath.Ext(name)
	base := name[:len(name)-len(ext)]
	for i := 0; i < 100; i++ {
		cand := fmt.Sprintf("%s_%s%s", base, randSuffix(4), ext)
		if _, err := os.Stat(filepath.Join(dir, cand)); os.IsNotExist(err) {
			return cand
		}
	}
	return name
}

// ListLocalFiles 列出文件池中的现有文件(不含子目录)
func ListLocalFiles(dir string) ([]LocalFile, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []LocalFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, LocalFile{Path: filepath.Join(dir, e.Name()), Size: info.Size()})
	}
	return out, nil
}
