package main

import (
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// SimState 本程序上传到云盘的垃圾文件/文件夹记录(图片不在其中, 永不删除)
// 持久化到 state.yaml, 重启后加载继续随机删除历史内容
type SimState struct {
	Files     []RemoteFile `yaml:"files"`    // 已上传的文件(可删除候选)
	Folders   []string     `yaml:"folders"`  // 创建过的文件夹(可删除候选)
	UpdatedAt time.Time    `yaml:"updated_at"`
}

func LoadSimState(path string) SimState {
	var st SimState
	data, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	if err := yaml.Unmarshal(data, &st); err != nil {
		warnf("解析状态文件 %s 失败(忽略, 重新开始记录): %v", path, err)
		return SimState{}
	}
	return st
}

// SaveSimState 原子写入, 避免写一半损坏
func SaveSimState(path string, st SimState) {
	st.UpdatedAt = time.Now()
	out, err := yaml.Marshal(st)
	if err != nil {
		warnf("序列化状态失败: %v", err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		warnf("写入状态文件失败 %s: %v", tmp, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		warnf("重命名状态文件失败 %s: %v", path, err)
	}
}
