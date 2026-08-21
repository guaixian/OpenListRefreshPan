# OpenListRefreshPan

OpenList(AList v3 API)网盘保活/刷新使用痕迹工具:模拟真人使用行为,防止网盘因长期无操作被回收。

## 功能

- **随机文件生成**:按配置随机生成 0~20GB 大小不一的文件(对数分布,小文件多大文件少),文件名/扩展名模拟真人风格(中英文)
- **随机上传**:随机挑选一个可用存储,随机创建 1~3 层文件夹,流式上传(带进度日志)
- **随机删除**:按概率随机删除历史文件或整个文件夹(只删本程序创建的内容),上传记录持久化到 `state.yaml`,重启后继续有效
- **真实图片抓取**(anime-pictures.net):顺序翻页抓全页原图(`download_image` → 307 → oimages + kira cookie 链路,魔数校验防假图),上传到**固定目录**(首次随机生成并持久化,也可配置指定),**图片永不删除**,页码进度持久化断点续抓
- **消息通知**:接入 NotificationServer,注册为直连零散服务,向 Nowa 网关用户(默认 `0001`)推送轮次汇总/图片进度/异常告警
- **详细日志**:分级(debug/info/warn/error),控制台+文件双写,按大小轮转
- **supervisor 托管**:持续运行模式,可 supervisor 守护

## 快速开始

```bash
# 1. 首次运行生成默认配置
./RefreshDriveUse            # 生成 config.yaml 后退出

# 2. 编辑 config.yaml(账号密码/文件规模/图片开关/通知等)
vim config.yaml

# 3. 运行
./RefreshDriveUse            # 持续模式(one_shot: false)
./RefreshDriveUse -once      # 只跑一轮(测试用)
./RefreshDriveUse -gen-only  # 只生成文件不上传
./RefreshDriveUse -v         # debug 详细日志
```

## 配置说明(节选)

```yaml
server: http://127.0.0.1:5244   # OpenList 地址
username: admin
password: "123456"

file_size_min_mb: 1             # 文件大小范围(MB), 最大 20480
file_size_max_mb: 300
interval_min_sec: 300           # 每轮随机间隔(秒)
interval_max_sec: 7200
delete_probability: 0.4         # 每轮删除概率
delete_folder_probability: 0.15 # 删除时删整个文件夹的概率

pictures:                       # 图片抓取(anime-pictures.net)
    enabled: true
    remote_dir: ""              # 固定目录, 留空=首次随机生成后固定
    start_page: 0               # 起始页, 之后每抓完一页自动 +1
    safe_only: false            # true=只抓全年龄
    interval_min_sec: 600       # 页间隔
    interval_max_sec: 10800

notify:                         # NotificationServer 通知(可选)
    enabled: false
    server: http://127.0.0.1:8090
    register_key: ""            # 服务端固定注册密钥(仅首次注册用)
    namespace: nowa
    recipient: "0001"           # Nowa 网关用户
```

完整字段见 `config.go` 注释。

## 跨平台编译

```bash
GOOS=linux GOARCH=amd64 go build -ldflags "-s -w" -o dist/RefreshDriveUse_linux_amd64 .
GOOS=linux GOARCH=arm64 go build -ldflags "-s -w" -o dist/RefreshDriveUse_linux_arm64 .
GOOS=linux GOARCH=arm GOARM=7 go build -ldflags "-s -w" -o dist/RefreshDriveUse_linux_armv7 .
```

## supervisor 托管(Linux)

见 `refreshdriveuse.conf`(放 `/etc/supervisor/conf.d/` 或 `/etc/supervisord.d/*.ini`):

```bash
sudo supervisorctl reread && sudo supervisorctl update
sudo supervisorctl status
```

注意:不要把名为 `supervisord.conf` 的片段文件放在当前目录执行 supervisorctl,会被误当主配置。

## 项目结构

| 文件 | 说明 |
|---|---|
| `client.go` | OpenList API 客户端(登录/存储/目录/流式上传/删除) |
| `gen.go` | 随机文件生成(1MB 缓冲流式, ChaCha8 随机内容) |
| `sim.go` | 主模拟流程(随机存储/目录/上传/删除, 并发安全) |
| `pics.go` | 图片抓取(顺序翻页全页, 断点续抓, 永不删除) |
| `state.go` | 上传记录持久化(重启续删) |
| `notify.go` | NotificationServer 通知(自动注册/凭据持久化/异步队列) |
| `notification/` | NotificationServer Go SDK(拷贝自其 sdk/go) |
| `logger.go` | 分级日志(控制台+文件, 轮转) |
