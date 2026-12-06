# stream-push — RTSP 推拉流压力测试工具

面向自研媒体服务器的 RTSP 压测工具：模拟大量真实推流客户端（可观看画面、可截图验证），并支持拉流侧并发压测与真实丢包分析。带 Web 管理界面，单文件部署。

## 特性

### 推流压测
- **持续推流模式**：`duration=0` 时一直推流直到手动停止，模拟真实摄像头
- **故障注入**：带宽限速、固定延迟、随机抖动、随机丢包率
- **随机断线重连**：按配置的间隔/时长范围主动断线并重连，统计重连次数
- **推流速度倍率**：0.25x ~ 4x，加速推流模拟更高负载
- **截图回验**：推流稳定后从服务端拉一帧 JPEG，验证画面真实可观看

### 拉流压测（N 推 M 拉）
- 拉流端总数或每流拉流端数，轮询分配到各推流
- **RTP 序列号真实丢包分析**：按序列号缺口统计真实丢包率
- **RFC 3550 抖动**：标准 interarrival jitter 计算
- **延迟分位数**：建连、首包耗时 P50/P95/P99

### 管理界面
- Web 控制台：任务创建 / 编辑 / 重新运行 / 停止 / 删除
- 实时进度（运行时长、帧数、重连、丢包、拉流统计）
- 报告与截图画廊，任务持久化（重启不丢历史）

## 快速开始

要求：Go ≥ 1.26、ffmpeg（截图验证用）。

```bash
# 编译
go build -o bin/stream-push-web.exe ./cmd/stream-push-web
go build -o bin/stream-push.exe ./cmd/stream-push
go build -o bin/testserver.exe ./cmd/testserver

# 启动 Web 控制台
bin/stream-push-web.exe -addr :8080 -data data -source assets/test.ts
# 打开 http://127.0.0.1:8080
```

本地没有测试服务器时，可先启动内置的多路 RTSP 测试服务器：

```bash
bin/testserver.exe -addr :8554
```

## CLI 用法

```bash
# 10 路推流 30 秒，自动截图验证
bin/stream-push.exe -url rtsp://127.0.0.1:8554/live/stream_%03d -n 10

# 持续推流 + 断线模拟 + 网络损伤 + 拉流压测
bin/stream-push.exe \
  -url rtsp://127.0.0.1:8554/live/stream_%03d \
  -n 20 -duration 0 -churn \
  -bandwidth 800 -loss 5 -latency 20 -jitter 10 \
  -play-per-stream 2
```

主要参数（完整见 `-h`）：

| 参数 | 说明 |
|---|---|
| `-n` | 推流路数 |
| `-duration` | 推流时长，`0` = 持续运行直到 Ctrl+C |
| `-transport` | `tcp` / `udp` |
| `-bandwidth` | 每流带宽上限 kbps（0 = 不限） |
| `-latency` / `-jitter` | 固定延迟 ms / 抖动 ±ms |
| `-loss` | 随机丢包率 % |
| `-churn` | 启用随机断线重连（`-churn-min-interval` 等可调） |
| `-speed` | 推流速度倍率 |
| `-play-count` / `-play-per-stream` | 拉流端总数 / 每流拉流端数 |
| `-screenshot` | 截图验证开关（`-shot-delay`、`-shot-interval`） |

输出：`out/report.html`（可视化报告）、`out/report.json`、`out/shots/`（截图）。

## REST API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/health` | 健康检查 |
| GET | `/api/config` | 默认配置 |
| GET | `/api/tasks` | 任务列表 |
| POST | `/api/tasks` | 创建并启动任务 |
| GET | `/api/tasks/{id}` | 任务详情（含实时进度） |
| PUT | `/api/tasks/{id}` | 编辑任务配置（非运行态） |
| POST | `/api/tasks/{id}/restart` | 以当前配置重新运行 |
| POST | `/api/tasks/{id}/stop` | 停止任务 |
| DELETE | `/api/tasks/{id}` | 删除任务及产物 |
| GET | `/api/tasks/{id}/report` | JSON 报告 |
| GET | `/api/tasks/{id}/shots/{file}` | 截图 |

## 工程结构

```
cmd/
  stream-push/        CLI 入口
  stream-push-web/    Web 管理服务
  testserver/         内置测试 RTSP 服务器
internal/
  runner/             压测编排（CLI/Web 共用）
  task/               任务管理与持久化
  server/             REST API + 嵌入式 Web UI
  player/             拉流压测（RTP 丢包/抖动分析）
  pusher/             推流（持续模式/故障注入/断线重连）
  source/  verify/  report/   素材解析、截图、报告
assets/test.ts        H.264 测试素材（可用 ffmpeg 替换）
```

## 测试素材

默认素材 `assets/test.ts`（640x360 / 25fps / H.264），可用 ffmpeg 自行生成或替换：

```bash
ffmpeg -f lavfi -i "testsrc2=size=640x360:rate=25:duration=20" \
  -c:v libx264 -preset medium -crf 18 -g 50 -pix_fmt yuv420p \
  -f mpegts -y assets/test.ts
```

## License

MIT
