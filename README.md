# 归流 · GuiLiu

一个受够了付费墙的分片并发下载器。Tauri 2 做壳，Go 写引擎；不吃 Node 服务，空闲时引擎常驻 35 MB 上下。

![version](https://img.shields.io/badge/version-0.7.0-fe6e00) ![engine](https://img.shields.io/badge/engine-Go%201.26-00add8) ![shell](https://img.shields.io/badge/shell-Tauri%202-24c8db)

![归流 0.7.0](docs/screenshot-0.7.0.png)

## 它是什么

- **分片并发**：单文件按连接数切成若干段，多段并行拉取，进度按段可视化。
- **断点续传**：每个任务的状态落在数据目录的 `jobs/<id>.json`，重启后接着下。
- **轻**：release 实测壳 28–30 MB；HTTP 空闲时引擎 16.9 MB，常驻 BitTorrent 客户端后 35.2 MB；8 连接跑 10 MB 文件峰值 22 MB；不 fork 子进程，不起 Node 服务。
- **本地通信**：引擎只监听 `127.0.0.1` 随机端口，端口与一次性 token 通过 stdout 握手 `GLD_READY <port> <token>` 交给 Tauri，前端每个请求带 `X-Guiliu-Token`。
- **无框架前端**：Vite + TypeScript + 原生 DOM，产物约 30 KB JS。
- **界面**：无边框窗口；左侧深色导航分「总览 / 下载管理 / 设置」三块，页头一个「+」开新建任务窗，主界面不再常驻输入条。
- **磁力与种子**：内嵌 BitTorrent 客户端（DHT + tracker），磁力链接或 `.torrent` 文件都行；多文件种子整目录落到下载目录下的种子名子目录，进度、对等连接数进同一套任务列表，暂停/继续/删除都生效。
- **剪贴板监视**：Rust 侧每 600 ms 读一次剪贴板序列号（不打开剪贴板），发现新的 http(s) 直链就弹出新建任务窗口并预填文件名与目录；同一链接不重复弹，可在设置里关掉。
- **全局限速**：引擎里一个令牌桶管住所有连接的总带宽，设置项改完立即生效，不必重启任务。
- **队列优先级**：任务分高 / 普通 / 低三档；并发满时按优先级出队，同档按创建时间先来先下。
- **批量操作**：列表多选后批量暂停、继续、移除、改优先级；输入框可一次粘贴多行，逐行建任务。
- **浏览器扩展**：右键链接或媒体交给归流，走本机 ingest 端口（只认 `chrome-extension://` 来源），应用里弹确认窗。
- **分类目录**：按扩展名把新任务落到 `视频 / 音频 / 图片 / 文档 / 压缩包 / 程序 / 其他` 子目录，七个子目录名都能改，整条规则可以关掉。
- **站点级限速**：给某些域名单独设上限，与全局限速串联（两个桶都过一遍，取更严的那个）。
- **完成后关机或休眠**：全部任务结束且至少完成一个时，60 秒倒计时后关机 / 睡眠，期间可在底部提示条里取消。
- **任务详情**：每个任务一行里点「详情」，看来源与最终地址、保存路径、大小、连接数、优先级、内容类型、时间戳，以及每段已完成字节。
- **队列拖拽排序**：下载管理里直接拖动行调整调度顺序，顺序落进任务状态文件，重启后仍然有效。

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
│  config ── settings.json        bittorrent ── anacrolix/torrent（懒启动）               │
│  procwatch ── 父进程没了就自尽                                                     │
└───────────────────────────────────────────────────────────────────────────────────────┘
```

数据目录（`%APPDATA%\com.guiliu.downloader`）：

| 路径 | 内容 |
| --- | --- |
| `settings.json` | 下载目录、连接数、并发任务数、全局限速、代理、完成后打开目录、分类目录开关与七个目录名、站点限速表、全部完成后的动作 |
| `jobs/<id>.json` | 任务元数据 + 每段已完成字节数 + 队列位置（原子写） |

下载文件本身落在 `settings.downloadDir`（开启分类时再进一层子目录），重名自动加 ` (1)`、` (2)`。

## 设计取舍

| 决策 | 理由 |
| --- | --- |
| Go 而不是 Rust 写引擎 | 引擎是可独立测试的纯逻辑；Go 的 goroutine + `os.File.WriteAt` 写分段代码最省事，交叉编译无痛。 |
| 本机 HTTP 而不是 Tauri IPC | 前端可在浏览器里带 `?port=&token=` 直接调试；SSE 推任务列表是天然的一对多广播。 |
| 每任务一个 JSON，不用数据库 | 任务数是几十级，状态文件小到可以整份原子重写；没有 schema 迁移负担。 |
| 段进度存在 `[]*atomic.Int64` | 下载热路径无锁；只在每 800 ms 刷盘和 push 视图时读一次。 |
| 服务器忽略 Range 时自动降级单流 | 有些 CDN 声称支持 Range 却返回 200。检测到就清空已写字节、退回单连接，而不是下出一个坏文件。 |
| 限速用令牌桶而不是每连接限速 | 用户要的是「总带宽不超」，按连接分账会让 8 连接各跑 1/8、任何一条掉速都浪费配额。桶在写盘之后按真实字节扣，改速率即时生效。 |
| 并发调度用一个有序队列，不用信号量 | 信号量只认到达顺序，没法让后到的高优先任务插队。调度器按 (优先级, 队列位置) 排序，槽位一空就取队首；队列位置可拖拽改写。 |
| 分类只在首次落盘时决定，不搬已完成文件 | 文件一旦写了一半就被搬到别的目录，会让已写入的偏移全废。所以分类只在 `prepare()` 里参与路径计算，且每个任务只算一次（`dirSorted`），重试也不会套娃。 |
| 站点限速与全局限速串联而非取小值 | 两个桶都过一遍，实际速率自然等于两者的较严值，不必在配置层做跨桶运算；改任一侧的限制都即时生效。 |
| 关机延迟 60 秒且可取消 | 下完就关机最容易误伤「后面还想顺手拖一个」的场景。给一分钟窗口、并在底部持续显示倒计时，是「有用」与「别吓人」的折中。 |
| 磁力/种子用 anacrolix/torrent，不用自研 | BT 的线协议、DHT 路由表、uTP 打洞每一项都是几周的坑；成熟库换来的是引擎 +13.5 MB 体积与 +18 MB 常驻内存，这个代价写在明面上比埋着好。 |
| BitTorrent 客户端懒启动 | 从不用磁力的人不该为此付内存。首次建种子任务才 `torrent.NewClient`，之后的 DHT 节点与 peer 连接复用同一个实例。 |
| 种子任务与 HTTP 任务共用一套 Job | 状态、优先级、队列位置、暂停/继续/删除、列表展示全部复用；只有执行体（`execute` 分派到 `executeTorrent`）与进度来源（`BytesCompleted`）不同。 |

## 浏览器扩展

`extension/` 是一个 MV3 扩展，把右键链接交给归流：

1. Chrome / Edge 打开 `chrome://extensions`，开「开发者模式」→「加载已解压的扩展程序」→ 选仓库里的 `extension/`。
2. 保持归流在运行，右键任意链接或媒体 → 「用归流下载此链接」。
3. 归流弹出新建任务窗，标题下注「从浏览器收到链接」，确认后入队。

扩展 POST 到 `http://127.0.0.1:17890/ingest`，引擎用 `Origin` 前缀把关：只有 `chrome-extension://` / `moz-extension://` 能进，网页脚本一律 403。端口被占用时引擎只在 stderr 记一行，应用照常可用。

> **只能手动加载。** Chrome 132 起禁用了 `--load-extension`（实测 Chrome 157 会打 `--load-extension is not allowed in Google Chrome, ignoring.` 并静默忽略），所以没有脚本能替你装扩展；用 CDP 的 `Extensions.loadUnpacked` 需要 `--enable-unsafe-extension-debugging` 且只在该进程里有效，不适合日常使用。`ingest` 端点与来源门禁已用 `curl -H 'Origin: chrome-extension://…'` 等价验证（202 / 403 / 预检 204），但扩展本身未在真实 Chrome 里点过右键菜单。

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

# 磁力/种子的端到端：起一个本机做种端，打印 magnet 与 peer 地址
pwsh -File scripts/build-engine.ps1
.\engine\bin\seedtool.exe -size 268435456 -port 52092 -rate 8
# 把输出的 magnet 与 127.0.0.1:52092 填进新建任务窗（或用 API 的 peers 字段）
```

`seedtool` 用 xorshift64 生成可复现的 payload，建种子、做种、打印 infoHash 与 sha256（`-save-torrent` 还会写一个 `.torrent` 文件给「选种子文件」入口用）。测试收尾时 anacrolix 偶发一行 `error closing storage: setting piece completion batch: database not open`，是它内部关闭顺序的噪音，不影响结果。

`range_server.py` 是一个 50 行的 Range 服务器：正文由 1 MiB 块合成，200 MB 的测试几乎不吃内存；`--rate` 用来把速度压到能观察暂停/续传的程度。`test-clipboard-click.ps1` 用 `PrintWindow` 抓窗口（不受遮挡影响）并用真实鼠标事件点按钮，避免 `SendKeys` 跨进程失灵。

## 打包

```powershell
pwsh -File scripts/build-engine.ps1
npm run tauri:build                   # 产出 src-tauri/target/release/bundle/nsis/*.exe
```

引擎以 Tauri resource 形式打进安装包（`engine/guiliu-engine.exe`），安装后随壳启动、随壳退出。

## 状态

0.7.0 可用：分片并发下载、暂停/继续、取消、重试、崩溃恢复、打开文件/打开位置、拖入或粘贴链接、一次粘贴多行批量建任务、剪贴板监视（复制直链即弹新建任务，可关）、新建任务弹窗（探测大小与文件名、改保存目录、连接数、优先级）、原生目录选择器、总览 / 下载管理 / 设置 三块导航、列表多选批量暂停/继续/移除/改优先级、全局限速（即时生效）、队列优先级调度、浏览器扩展接管下载、按类型分目录、站点级限速、全部完成后关机/休眠（可取消）、任务详情（含分段明细）、队列拖拽排序、**页头「+」入口与磁力/种子下载**、SSE 实时刷新、无边框自绘标题栏。

实测（本机，Windows 11 x64）：引擎峰值常驻内存 22 MB；空载 release 版壳 28–30 MB + 引擎 16.5 MB；WebView2 渲染进程另占约 120 MB（系统组件，不属于应用自有开销）。限速 500 KB/s 时 8 连接合计稳定在 500 KiB/s（512,960 B/s），改回不限速后 3 秒内回到 15 MB/s；站点限速 4000 KB/s 时 `127.0.0.1` 的 8 连接合计约 4.02 MB/s；开启分类后 `.mp4` 落到 `…\GuiLiu\视频\demo.mp4`；全部任务完成时底部弹「59 秒后关机」，点取消后倒计时消失、关机未执行；拖最后一行到首行后队列位置与 API 返回顺序同步改写；磁力任务 256 MiB @ 8 MiB/s 从本机做种端拉完，落盘字节数与 sha256 与做种端逐字节一致；建过种子任务后引擎常驻从 16.9 MB 涨到 35.2 MB。

已知缺口（下一版候选）：镜像/多源下载、FTP、代理认证、任务搜索与筛选记忆、下载完成通知、托盘与开机自启、多语言、BT 做种（只下不做种）。

## 版本

`package.json`、`src-tauri/Cargo.toml`、`src-tauri/tauri.conf.json`、`extension/manifest.json` 四处同步，`scripts/build-engine.ps1` 会把版本注入引擎二进制。发版时先 `scripts/set-version.ps1 -Version x.y.z` 改齐，再跑一次不带参数的校验一致性。

## 许可证

MIT
