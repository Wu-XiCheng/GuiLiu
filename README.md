# 归流 · GuiLiu

一个受够了付费墙的分片并发下载器。Tauri 2 做壳，Go 写引擎，进程常驻内存压到 **20 MB 出头**。

![version](https://img.shields.io/badge/version-0.4.0-fe6e00) ![engine](https://img.shields.io/badge/engine-Go%201.24-00add8) ![shell](https://img.shields.io/badge/shell-Tauri%202-24c8db)

![归流 0.4.0](docs/screenshot-0.4.0.png)

## 它是什么

- **分片并发**：单文件按连接数切成若干段，多段并行拉取，进度按段可视化。
- **断点续传**：每个任务的状态落在数据目录的 `jobs/<id>.json`，重启后接着下。
- **轻**：release 实测壳 28 MB、引擎 16.9 MB 常驻；8 连接跑 10 MB 文件峰值 22 MB；不 fork 子进程，不起 Node 服务。
- **本地通信**：引擎只监听 `127.0.0.1` 随机端口，端口与一次性 token 通过 stdout 握手 `GLD_READY <port> <token>` 交给 Tauri，前端每个请求带 `X-Guiliu-Token`。
- **无框架前端**：Vite + TypeScript + 原生 DOM，产物约 15 KB JS。
- **界面**：无边框窗口；左侧深色导航分「总览 / 下载管理 / 设置」三块，右侧暖白工作区；单一橙色强调。
- **剪贴板监视**：Rust 侧每 600 ms 读一次剪贴板序列号（不打开剪贴板），发现新的 http(s) 直链就弹出新建任务窗口并预填文件名与目录；同一链接不重复弹，可在设置里关掉。

## 架构

```
┌─────────────────────────┐        invoke("engine_info")        ┌──────────────────────────┐
│  Tauri 窗口 (WebView2)  │ ──────────────────────────────────▶ │  Rust 壳 (src-tauri)      │
│  Vite + TS 前端         │                                     │  spawn / kill sidecar     │
└───────────┬─────────────┘                                     └────────────┬─────────────┘
            │ HTTP + SSE（X-Guiliu-Token）                                  │ stdout 握手
            ▼                                                               ▼
┌───────────────────────────────────────────────────────────────────────────────────────┐
│  Go 引擎 (engine/cmd/guiliu-engine)                                                    │
│  api ── 路由/鉴权/CORS/SSE      download ── Manager → Job → 分段 goroutine → WriteAt    │
│  config ── settings.json        procwatch ── 父进程没了就自尽                            │
└───────────────────────────────────────────────────────────────────────────────────────┘
```

数据目录（`%APPDATA%\com.guiliu.downloader`）：

| 路径 | 内容 |
| --- | --- |
| `settings.json` | 下载目录、连接数、并发任务数、代理、完成后打开目录 |
| `jobs/<id>.json` | 任务元数据 + 每段已完成字节数（原子写） |

下载文件本身落在 `settings.downloadDir`，重名自动加 ` (1)`、` (2)`。

## 设计取舍

| 决策 | 理由 |
| --- | --- |
| Go 而不是 Rust 写引擎 | 引擎是可独立测试的纯逻辑；Go 的 goroutine + `os.File.WriteAt` 写分段代码最省事，交叉编译无痛。 |
| 本机 HTTP 而不是 Tauri IPC | 前端可在浏览器里带 `?port=&token=` 直接调试；SSE 推任务列表是天然的一对多广播。 |
| 每任务一个 JSON，不用数据库 | 任务数是几十级，状态文件小到可以整份原子重写；没有 schema 迁移负担。 |
| 段进度存在 `[]*atomic.Int64` | 下载热路径无锁；只在每 800 ms 刷盘和 push 视图时读一次。 |
| 服务器忽略 Range 时自动降级单流 | 有些 CDN 声称支持 Range 却返回 200。检测到就清空已写字节、退回单连接，而不是下出一个坏文件。 |

## 开发

前置：Node ≥ 20、Rust ≥ 1.77（含 MSVC 工具链）、Go ≥ 1.24。

```powershell
npm install
pwsh -File scripts/build-engine.ps1     # 产出 engine/bin/guiliu-engine.exe
npm run tauri:dev                        # 起 Vite + 编译壳 + 拉起引擎
```

只调前端（不起 Tauri）：

```powershell
pwsh -File scripts/build-engine.ps1
# 另开一个终端手动起引擎，把输出的 port/token 填进 URL
.\engine\bin\guiliu-engine.exe --data-dir .\dev-data
# 浏览器打开 http://127.0.0.1:1420/?port=<port>&token=<token>
```

## 测试

```powershell
pwsh -File scripts/test-engine.ps1    # go vet + go test ./...（含断点续传、Range 降级、鉴权、SSE）
pwsh -File scripts/smoke-engine.ps1   # 真实公网下载 10 MB，校验字节数与内存峰值

# 进程被杀后的恢复：先起本地限速服务器，再跑崩溃恢复测试
python scripts/range_server.py 8899 100 --rate 2000000
pwsh -File scripts/test-resume-restart.ps1   # 下载中强杀引擎 → 重启 → 恢复 → 续传 → 逐字节校验

# 剪贴板监视（需先安装最新包）：复制链接 → 等弹窗 → 点开始 → 查任务落盘
pwsh -File scripts/test-clipboard-click.ps1
```

`range_server.py` 是一个 50 行的 Range 服务器：正文由 1 MiB 块合成，200 MB 的测试几乎不吃内存；`--rate` 用来把速度压到能观察暂停/续传的程度。`test-clipboard-click.ps1` 用 `PrintWindow` 抓窗口（不受遮挡影响）并用真实鼠标事件点按钮，避免 `SendKeys` 跨进程失灵。

## 打包

```powershell
pwsh -File scripts/build-engine.ps1
npm run tauri:build                   # 产出 src-tauri/target/release/bundle/nsis/*.exe
```

引擎以 Tauri resource 形式打进安装包（`engine/guiliu-engine.exe`），安装后随壳启动、随壳退出。

## 状态

0.4.0 可用：分片并发下载、暂停/继续、取消、重试、崩溃恢复、打开文件/打开位置、拖入或粘贴链接、**剪贴板监视（复制直链即弹新建任务，可关）**、新建任务弹窗（探测大小与文件名、改保存目录与连接数）、原生目录选择器、**总览 / 下载管理 / 设置 三块导航**、SSE 实时刷新、无边框自绘标题栏。

实测（本机，Windows 11 x64）：引擎峰值常驻内存 22 MB；空载 release 版壳 28–30 MB + 引擎 16.5 MB；WebView2 渲染进程另占约 120 MB（系统组件，不属于应用自有开销）。本机 Range 服务器上 8 连接拉 200 MB 无吞吐瓶颈；公网速度取决于服务器限速。

已知缺口（下一版）：全局限速、浏览器扩展接管下载、任务列表批量操作、多任务同时下载时的队列优先级。

## 版本

`package.json`、`src-tauri/Cargo.toml`、`src-tauri/tauri.conf.json` 三处同步，`scripts/build-engine.ps1` 会把版本注入引擎二进制。发版时先改这三处，再 `scripts/set-version.ps1` 校验一致性。

## 许可证

MIT
