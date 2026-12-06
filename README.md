# douyin-cap

抖音直播**弹幕 / 礼物 / 人流**抓取 —— Go 极简版。只连一个直播间，把消息打到控制台：没有界面，不落盘，不建数据库。

```
房间 60829777 → 7715676305643424521
标题 迪士尼在逃公主👸正在直播  主播 迪士尼在逃公主👸
11:56:05 已连上弹幕流
11:56:06 弹幕 OVO（上学中）: 我小名叫豆豆
11:56:07 礼物 大哥 送出 玫瑰 ×10 (¥1.00)
11:56:08 进场 新来的
11:56:09 关注 粉丝
11:56:10 在线 3705 · 累计观众 96444 · 点赞 142277
11:56:11 主播已下播
```

## 编译

需要 Go 1.26+（goja 的要求；本机 go 版本更低时会按 `GOTOOLCHAIN=auto` 自动下载工具链）：

```bash
go build -o douyin-cap.exe .
```

产物是单个可执行文件（约 22MB，内置签名 SDK 和 JS 引擎，不需要 Node）。
想小一点可以 `go build -ldflags "-s -w" -o douyin-cap.exe .`（约 15MB）。

## 用法

```bash
# 房间号
douyin-cap -room 60829777

# 或者直播链接
douyin-cap -room https://live.douyin.com/60829777

# 抓礼物要登录态 Cookie（匿名只收得到弹幕和人流）
douyin-cap -room 60829777 -cookie "ttwid=...; sessionid=..."

# 也可以用环境变量
set DOUYIN_COOKIE=ttwid=...; sessionid=...
douyin-cap -room 60829777
```

`Ctrl+C` 退出。断线会自动重连，下播后重开（内部房间号变了）也会自动换过去。

## 输出说明

| 行 | 含义 |
| --- | --- |
| `弹幕 昵称: 内容` | 普通聊天 |
| `礼物 昵称 送出 礼物名 ×数量 (¥金额)` | 付费礼物；免费礼物显示 `(免费)` |
| `进场 昵称` / `关注 昵称` / `粉丝团 …` | 观众动作 |
| `在线 N · 累计观众 M · 点赞 K` | 人流读数，最多 5 秒打一行，避免刷屏 |
| `主播已下播` | 房间控制消息 |

点赞消息只累计不逐条打印；未知消息类型直接忽略。想改格式就改 `main.go` 里的 `printMessage`。

## 实现

| 文件 | 作用 |
| --- | --- |
| `main.go` | 参数、重连循环、控制台打印 |
| `douyin.go` | 房间解析（enter 接口）、wss 长连接、心跳、ack |
| `signer.go` | 签名：MD5 握手参数 → `X-Ms-Stub` → 用 goja 跑抖音的 `webmssdk.js` 得到 `signature` |
| `proto.go` | 手写 protobuf 解析（只有 varint / length-delimited），无 protoc、无生成代码 |
| `webmssdk.js` | 抖音前端签名 SDK（GPL-3.0，来自 douyin-danma-listener） |

流程：`enter` 拿内部 `room_id` → 拼参数求签名 → 连 `wss://webcast100-ws-web-hl.douyin.com/webcast/im/push/v2/` → 每 8 秒发 `:\x02hb` 心跳 → 收到 `PushFrame`（protobuf）→ `gzip` 解压 → `Response` → 逐条按 `method` 解析。

## 测试

```bash
go vet ./...
go test ./...
```

测试覆盖：帧解码、弹幕/礼物/人流字段、ack 编码、房间号解析（含链接和中文文案）。

## 已知限制

- 抖音协议非公开，随时可能变；改版后需要更新 `webmssdk.js` 或字段号。
- **礼物消息只下发给登录态**，匿名连上只能看到弹幕和人流。
- 进场/关注等消息抖音只对部分用户下发，是样本值。
- 只读，不发言、不点赞、不送礼。

## 许可

因内置 `webmssdk.js`（来自 GPL-3.0 的 douyin-danma-listener），本项目整体以 **GPL-3.0-or-later** 发布。
