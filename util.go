package main

import (
	"math"
	"math/rand/v2"
	"time"
)

// ---- 通用随机工具(模拟真人口吻的命名) ----

var folderWords = []string{
	"Documents", "Photos", "Videos", "Backup", "backup", "Movies", "Music",
	"Work", "work", "Study", "Archive", "archive", "Download", "downloads",
	"Pictures", "Camera", "Projects", "notes", "data", "misc", "temp",
	"2024", "2025", "2026", "老照片", "资料", "学习资料", "工作文件", "备份",
}

var fileWords = []string{
	"IMG", "VID", "DSC", "report", "notes", "meeting", "draft", "final",
	"presentation", "homework", "movie", "clip", "song", "dataset", "export",
	"backup", "scan", "photo", "video", "record", "log", "dump", "资料",
	"文档", "录像", "照片", "作业", "总结", "报表",
}

var fileExts = []string{
	".zip", ".rar", ".7z", ".mp4", ".mkv", ".avi", ".mov", ".mp3", ".flac",
	".jpg", ".png", ".heic", ".pdf", ".docx", ".xlsx", ".pptx", ".iso",
	".tar", ".gz", ".bin", ".dat", ".txt", ".csv",
}

const alphaNum = "abcdefghijklmnopqrstuvwxyz0123456789"

func randInt(min, max int) int { // 闭区间 [min, max]
	if max <= min {
		return min
	}
	return min + rand.IntN(max-min+1)
}

func randFloat() float64 { return rand.Float64() }

func randChoice[T any](s []T) T { return s[rand.IntN(len(s))] }

func randSuffix(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = alphaNum[rand.IntN(len(alphaNum))]
	}
	return string(b)
}

// RandomFolderName 生成类似真人的文件夹名, 如 Photos_2026-08-20_a3f9 / 资料_x71k
func RandomFolderName() string {
	word := randChoice(folderWords)
	switch rand.IntN(3) {
	case 0:
		return word + "_" + time.Now().Format("2006-01-02") + "_" + randSuffix(4)
	case 1:
		return word + "_" + randSuffix(randInt(3, 6))
	default:
		return word + time.Now().Format("20060102")
	}
}

// RandomFileName 生成类似真人的文件名
func RandomFileName() string {
	word := randChoice(fileWords)
	ext := randChoice(fileExts)
	switch rand.IntN(4) {
	case 0:
		return word + "_" + randSuffix(6) + ext
	case 1:
		return word + time.Now().Format("20060102_150405") + ext
	case 2:
		return word + "_" + time.Now().Format("2006-01-02") + ext
	default:
		return word + "_" + randSuffix(4) + ext
	}
}

// randSizeBytes 在对数尺度上取随机大小, 更接近真人文件分布(小文件多, 大文件少)
func randSizeBytes(minMB, maxMB int) int64 {
	if maxMB <= minMB {
		return int64(minMB) << 20
	}
	if minMB <= 0 {
		// 允许 0 字节文件: 5% 概率直接 0, 其余从 1MB 起
		if rand.Float64() < 0.05 {
			return 0
		}
		minMB = 1
	}
	lnMin := math.Log2(float64(minMB))
	lnMax := math.Log2(float64(maxMB))
	mb := math.Pow(2, lnMin+rand.Float64()*(lnMax-lnMin))
	return int64(mb) << 20
}
