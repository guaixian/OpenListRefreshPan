package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"time"
)

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%cB", float64(n)/float64(div), "KMGT"[exp])
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[refresh] ")

	configPath := flag.String("config", "config.yaml", "配置文件路径(YAML)")
	once := flag.Bool("once", false, "只执行一轮后退出(覆盖配置中的 one_shot)")
	genOnly := flag.Bool("gen-only", false, "只在本地生成随机文件, 不上传")
	verbose := flag.Bool("v", false, "等同 log_level=debug, 输出详细日志")
	flag.Parse()

	cfg, err := LoadConfig(*configPath)
	if err != nil {
		log.Printf("%v", err)
		os.Exit(1)
	}
	if *once {
		cfg.OneShot = true
	}
	if *verbose {
		cfg.LogLevel = "debug"
	}

	if err := InitLogger(cfg.LogLevel, cfg.LogFile, cfg.LogMaxMB); err != nil {
		log.Printf("日志初始化失败: %v", err)
		os.Exit(1)
	}
	infof("启动: server=%s user=%s local_dir=%s 文件数量=%d~%d 文件大小=%d~%dMB 间隔=%d~%ds one_shot=%v log_level=%s",
		cfg.Server, cfg.Username, cfg.LocalDir,
		cfg.FileCountMin, cfg.FileCountMax, cfg.FileSizeMinMB, cfg.FileSizeMaxMB,
		cfg.IntervalMinSec, cfg.IntervalMaxSec, cfg.OneShot, cfg.LogLevel)

	// 消息通知(注册为直连零散服务 -> 发给 Nowa 网关用户)
	if cfg.Notify.Enabled {
		notify = NewNotifier(&cfg.Notify)
	}

	if *genOnly {
		files, err := GenerateFiles(cfg.LocalDir, cfg)
		if err != nil {
			errorf("生成失败: %v", err)
			os.Exit(1)
		}
		infof("已生成 %d 个文件到 %s", len(files), cfg.LocalDir)
		return
	}

	sim := NewSimulator(cfg)
	if err := sim.Run(); err != nil {
		errorf("退出: %v", err)
		if notify != nil {
			notify.Shutdown(10 * time.Second)
		}
		os.Exit(1)
	}
	if notify != nil {
		notify.Shutdown(10 * time.Second) // 退出前清空通知队列, 防丢消息
	}
}
