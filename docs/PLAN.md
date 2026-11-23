# 归流下载器 · 开发规划

> 项目名：**归流**（GuiLiu）— 分片并发高速下载器
> 仓库：`E:\Program\guiliu-downloader`
> 版本：`0.1.0`（SemVer：主版本.次版本.修订号）
> 立项：2026-11-23

## 1. 目标

做一个自用的 IDM 替代品：多连接分片下载、断点续传、暂停/恢复、实时速度与进度。
硬约束：**尽可能小的内存开销与进程占用**。

非目标（v0.x 明确不做）：浏览器扩展接管、BT/磁力、视频站点嗅探、云盘协议、账号体系。

## 2. 技术选型与理由

| 层 | 选择 | 理由 |
| --- | --- | --- |
| 桌面壳 | Tauri 2（Rust） | 安装包小、无 Electron 的 Node 运行时；系统 WebView2 复用 |
| 前端 | TypeScript + Vite，原生 DOM，无框架 | React/Vue 运行时会让 WebView 常驻内存多几十 MB；本 UI 复杂度不需要框架 |
| 下载引擎 | Go 1.27 sidecar | goroutine 做分片并发最省事；静态编译单文件；常驻 RSS 目标 < 30 MB |
| 进程通信 | 本机 HTTP (127.0.0.1 随机端口) + SSE | 调试方便（curl 可直连）；SSE 推送进度，避免轮询 |
| 状态持久化 | 每任务一个 `<file>.gld.json` + 设置 `settings.json` | 无数据库；崩溃后按任务文件恢复 |

### 进程与内存预算

- Tauri 主进程：~10–20 MB
- WebView2 进程组：~60–120 MB（系统组件，无法消除；前端轻量化把增量压到最低）
- Go sidecar：**目标 < 30 MB RSS**（8 连接 × 64 KB 缓冲 ≈ 0.5 MB，其余为运行时）
- 合计：约 4–6 个进程（WebView2 多进程架构决定），无 Node 常驻进程。

## 3. 架构

```
┌──────────────────────── Tauri 2 (Rust) ────────────────────────┐
│  spawn sidecar → 读 stdout 握手 `GLD_READY <port>` → kill on exit│
│  WebView2: TypeScript UI  ── fetch/SSE ──► 127.0.0.1:<port>     │
└────────────────────────────────────────────────────────────────┘
                                    │
┌──────────────────── Go sidecar (guiliu-engine) ────────────────┐
│ HTTP API  /api/jobs /api/settings /api/events(SSE)             │
│ Scheduler 并发任务闸门                                          │
│ Downloader: probe → split segments → N goroutines Range 写入    │
│ State: <file>.gld.json（分段 offset / ETag / 大小）             │
└────────────────────────────────────────────────────────────────┘
```

### 下载流程

1. **探测**：HEAD；失败或信息不足则 `GET Range: bytes=0-0`。取 `Content-Length`、
   `Accept-Ranges`/206、`Content-Disposition`、`ETag`、`Last-Modified`、最终 URL。
2. **定名**：Content-Disposition（RFC 5987）→ URL path → `download`；同名自动加 ` (1)`。
3. **分片**：支持 Range 且大小已知时，均分 N 段（N=连接数，段边界对齐，末段含尾）。
   不支持 Range 或大小未知 → 单流下载。
4. **写入**：`os.Create` + `Truncate(size)` 预占大小；每段用 `WriteAt` 写自己的区间。
5. **续传**：每段记录已写 offset，每 ~1 s（或 8 MB）落盘 `gld.json`；暂停/崩溃/重启后
   校验 `ETag`/`Last-Modified`/大小一致才续传，否则重下。
6. **收尾**：校验总字节数；删除状态文件；状态置 completed。

### 失败与边界

- 单段网络错误：指数退避重试（最多 5 次），从该段断点继续。
- 服务器忽略 Range 返回 200：该段退化为单流，从 0 重下（丢弃旧分段）。
- 磁盘写失败：任务置 error，保留状态文件供重试。
- 暂停：cancel 各段 context，flush 状态；恢复新建 context。
- 取消：停 goroutine，删除临时文件与状态文件。
- 关闭应用：Tauri 先通知 sidecar `/api/shutdown`（flush 状态）再 kill。

## 4. 里程碑

| 里程碑 | 内容 | 验收 |
| --- | --- | --- |
| M1 引擎核心 | Go HTTP API、探测、分片并发、写盘、进度 | 本地 Range 测试服务器：8 连接下载校验 SHA/大小 |
| M2 续传与生命周期 | 暂停/恢复/取消、状态文件、并发任务闸门 | 中断进程后重启续传，最终文件字节一致 |
| M3 Tauri 集成 | sidecar 打包/握手/退出清理、前端 UI | `tauri build` 产物双击可用 |
| M4 打磨 | 设置、列表筛选、打开文件/目录、错误提示 | 手动走查 + 真实站点下载 |
| M5 交付 | 版本号统一、README、Git 历史、打包产物 | 构建/测试/真实下载三证 |

## 5. 版本管理

SemVer。版本号同步点（发布脚本校验）：

- `package.json` → `version`
- `src-tauri/tauri.conf.json` → `version`
- `src-tauri/Cargo.toml` → `package.version`
- `engine/internal/version/version.go` → `Version`
- 页面页脚显示（由 `/api/health` 返回，避免前端再写死一份）

## 6. 测试策略

- Go 单测：分段切分、文件名解析、状态文件往返、不支持 Range 的回退。
- Go 集成测试：`httptest` 起支持 Range 的服务器，多连接下载后逐字节比对；
  模拟中途断开验证续传。
- 真实下载：Cloudflare speed 测试文件 / Go 官方 zip，记录耗时与平均速度。
- 前端：`tsc --noEmit`；Tauri 构建产物启动冒烟（CDP 抓控制台异常 + 截图）。
