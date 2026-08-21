package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// 日志级别
type LogLevel int

const (
	LevelDebug LogLevel = iota
	LevelInfo
	LevelWarn
	LevelError
)

func parseLevel(s string) LogLevel {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

var (
	logger     *log.Logger
	loggerLvl  = LevelInfo
	loggerFile *os.File
)

// InitLogger 初始化日志: 同时写控制台与文件, 支持按大小轮转(保留1个备份)
// filePath 为空则只输出到控制台
func InitLogger(level, filePath string, maxMB int) error {
	loggerLvl = parseLevel(level)
	writers := []io.Writer{os.Stdout}

	if filePath != "" {
		if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil && filepath.Dir(filePath) != "." {
			return fmt.Errorf("创建日志目录失败: %w", err)
		}
		// 启动时轮转: 超过 maxMB 则改名为 .1 (覆盖旧备份)
		if maxMB > 0 {
			if st, err := os.Stat(filePath); err == nil && st.Size() > int64(maxMB)<<20 {
				_ = os.Remove(filePath + ".1")
				_ = os.Rename(filePath, filePath+".1")
			}
		}
		f, err := os.OpenFile(filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return fmt.Errorf("打开日志文件失败: %w", err)
		}
		loggerFile = f
		writers = append(writers, f)
	}

	logger = log.New(io.MultiWriter(writers...), "[refresh] ", log.LstdFlags|log.Lmsgprefix)
	return nil
}

func logAt(l LogLevel, tag, format string, args ...any) {
	if logger == nil {
		// 日志系统未初始化时退化到标准输出
		log.Printf(format, args...)
		return
	}
	if l < loggerLvl {
		return
	}
	logger.Printf(tag+" "+format, args...)
}

func debugf(format string, args ...any) { logAt(LevelDebug, "[DEBUG]", format, args...) }
func infof(format string, args ...any)  { logAt(LevelInfo, "[INFO] ", format, args...) }
func warnf(format string, args ...any)  { logAt(LevelWarn, "[WARN] ", format, args...) }
func errorf(format string, args ...any) { logAt(LevelError, "[ERROR]", format, args...) }
