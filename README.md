# 归流 · GuiLiu

**简体中文** · [English](README.en.md)

一个受够了付费墙的分片并发下载器。Tauri 2 做壳，Go 写引擎；不吃 Node 服务，空闲时引擎常驻 35 MB 上下。

[![version](https://img.shields.io/github/v/release/Wu-XiCheng/GuiLiu)](https://github.com/Wu-XiCheng/GuiLiu/releases/latest) ![engine](https://img.shields.io/badge/engine-Go%201.26-00add8) ![shell](https://img.shields.io/badge/shell-Tauri%202-24c8db)

![归流 0.7.0](docs/screenshot-0.7.0.png)

## 安装

在 [最新发行版](https://github.com/Wu-XiCheng/GuiLiu/releases/latest) 的 Assets 中选择 Windows x64 安装包 `GuiLiu-<版本>-windows-x64-setup.exe`。安装包内置 Chrome 和 Edge 扩展，安装方法见下文。Android 投递助手可单独下载，文件名为 `GuiLiu-Share-<版本>-android.apk`。

## 它是什么

- **分片并发**：单文件按连接数切成若干段，多段并行拉取，进度按段可视化。可用多个 HTTP(S) 镜像分担流量，并核验 SHA-256。
- **断点续传**：每个任务的状态落在数据目录的 `jobs/<id>.json`，重启后接着下。
- **轻**：release 实测壳 28–30 MB；HTTP 空闲时引擎 16.9 MB，常驻 BitTorrent 客户端后 35.2 MB；8 连接跑 10 MB 文件峰值 22 MB；不 fork 子进程，不起 Node 服务。
- **本地通信**：引擎只监听 `127.0.0.1` 随机端口，端口与一次性 token 通过 stdout 握手 `GLD_READY <port> <token>` 交给 Tauri，前端每个请求带 `X-Guiliu-Token`。
- **无框架前端**：Vite + TypeScript + 原生 DOM，产物约 30 KB JS。
- **界面**：深蓝导航、浅灰工作区与青绿操作色。总览显示实时速率和最近 60 秒趋势，下载管理按列呈现进度、传输和状态，设置按主题分组。
- **磁力与种子**：内嵌 BitTorrent 客户端（DHT + tracker），磁力链接或 `.torrent` 文件都行；多文件种子整目录落到下载目录下的种子名子目录，进度、对等连接数进同一套任务列表，暂停/继续/删除都生效。
- **下载收件箱**：复制 HTTP(S)、FTP、FTPS 文件直链或磁力链接会静默收录，可在侧栏或托盘中打开、去重和批量添加。允许的 HTTP(S) 文件后缀在「设置 → 剪贴板监听」编辑。主动点击浏览器下载仍可打开确认窗。
- **全局限速**：引擎里一个令牌桶管住所有连接的总带宽，设置项改完立即生效，不必重启任务。
- **队列优先级**：任务分高 / 普通 / 低三档；并发满时按优先级出队，同档按创建时间先来先下。
- **批量操作**：列表多选后批量暂停、继续、移除、改优先级；输入框可一次粘贴多行，逐行建任务。
- **浏览器扩展**：直接点击网页下载链接可呼出归流确认窗。网页文件链接和音视频旁提供「使用归流下载」按钮。
- **系统托盘**：关闭主窗口后，归流继续下载并接收剪贴板和浏览器链接。单击托盘图标或再次启动归流即可恢复窗口，右键托盘图标选择「退出归流」结束应用。
- **下载计划**：新建任务可选择稍后下载或指定开始时间。下载管理可以暂停新任务派发、恢复队列或暂停全部任务，设置可指定每天的派发时段。
- **多下载队列**：每个队列可单独设置并发数、每日派发时段和暂停状态。下载管理可按队列筛选，任务详情可移动任务。
- **任务和链接管理**：按文件类别、状态和关键字筛选，导入或导出纯文本链接，支持 `part[01:10].zip` 连号链接。已暂停或出错的 HTTP 任务可以在详情中验证并替换失效地址。
- **Windows 行为**：可设置登录后启动到托盘、播放提示音，以及分别发送下载完成和失败通知。点击运行期间收到的通知，可回到相应任务。
- **分类目录**：按扩展名把新任务落到 `视频 / 音频 / 图片 / 文档 / 压缩包 / 程序 / 其他` 子目录，七个子目录名都能改，整条规则可以关掉。
- **站点级限速**：给某些域名单独设上限，与全局限速串联（两个桶都过一遍，取更严的那个）。
- **完成后关机或休眠**：全部任务结束且至少完成一个时，60 秒倒计时后关机 / 睡眠，期间可在底部提示条里取消。
- **任务详情**：每个任务一行里点「详情」，看来源与最终地址、保存路径、大小、连接数、优先级、内容类型、时间戳，以及每段已完成字节。
- **队列拖拽排序**：下载管理里直接拖动行调整调度顺序，顺序落进任务状态文件，重启后仍然有效。

## 架构

```mermaid
flowchart TB
    UI["Tauri 窗口（WebView2）<br/>Vite + TypeScript"]
    Rust["Rust 壳（src-tauri）"]

    subgraph Engine["Go 下载引擎"]
        Main["engine/cmd/guiliu-engine"]
        API["api<br/>路由、鉴权、CORS、SSE"]
        Download["download<br/>Manager → Job → 并发分片 → WriteAt"]
        Config["config<br/>settings.json"]
        BT["bittorrent<br/>anacrolix/torrent，按需启动"]
        Watch["procwatch<br/>父进程退出时关闭引擎"]

        Main --> API
        Main --> Watch
        API --> Download
        API --> Config
        Download --> BT
    end

    UI -->|"invoke('engine_info')"| Rust
    UI -->|"本机 HTTP / SSE，使用会话令牌"| API
    Rust -->|"启动和停止 sidecar"| Main
    Main -->|"stdout 握手返回端口和令牌"| Rust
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

Windows 安装包随附用于 Chrome 和 Edge 的 MV3 扩展。安装结束时可打开「浏览器扩展」设置页，也可稍后从归流的设置进入。页面提供浏览器入口和扩展目录。

1. 从归流打开对应浏览器的扩展管理页，开启「开发者模式」，选择「加载已解压的扩展程序」，并选中安装目录内的 `browser-extension`。开发环境使用仓库里的 `extension/`。已从同一目录加载的扩展可在更新后点击「重新加载」，然后刷新目标网页。若之前从别处加载过归流，先移除旧版本再切换目录。
2. 在网页里直接点击下载链接。浏览器识别为可接管下载后，归流会弹出确认窗。归流未运行或未接收时，浏览器会继续下载。
3. 将鼠标移到压缩包等文件链接上，或查看音视频旁的「使用归流下载」。扩展工具栏仍可查看资源列表，并可分别开关自动接管和网页按钮。
4. 工具栏的「接管规则」可设置文件后缀、排除站点和排除地址。文件后缀用空格或换行分隔，可填 `tar.gz` 或 `*`。站点规则 `*.example.com` 同时匹配主域和子域，下载地址规则末尾加 `*` 表示按前缀匹配。资源列表勾选多项后可一次发送，归流会显示同一个批量确认窗。
5. HTTP 下载因临时地址过期而失败时，可在原网页再次点击下载。确认窗找到唯一的候选任务时会提供「验证并继续」。归流逐项核对最终站点、路径、文件大小、强 ETag 和实际分片响应。服务器无法证明文件一致时会保留原进度。

扩展需要浏览器下载权限和 HTTP(S) 站点权限。归流接收前会暂时暂停浏览器下载，接收成功后取消浏览器的副本。自动接管适用于可确认来源的 HTTP(S) GET 下载，其他浏览器下载按原流程处理。每个标签页的嗅探列表存放在浏览器会话中，链接和文件名通过 `http://127.0.0.1:17890/ingest` 发送给本机归流。依赖浏览器登录态的链接可能需要关闭自动接管。

## 媒体下载

浏览器可将 HLS（`m3u8`）、DASH（`mpd`）和哔哩哔哩、YouTube、Vimeo、Dailymotion 的视频页交给归流。视频页使用稳定的页面地址，归流自动解析可用的媒体流并合并音视频。普通公开点播也可直接粘贴链接创建任务。

「设置 → 媒体下载」显示本机工具检测结果。媒体任务需要 [yt-dlp 官方发行版](https://github.com/yt-dlp/yt-dlp/releases) 和 [FFmpeg](https://ffmpeg.org/download.html)，YouTube 通常还需要兼容的 Node.js 或 Deno。可将这些工具放入系统 PATH，Windows 也可使用 `%LOCALAPPDATA%\GuiLiuMedia\bin`。工具独立更新，网站接口变化后可单独升级 yt-dlp。需要登录、付费权限或受保护的播放源能否下载由站点和当前工具能力决定。


## BT Tracker

打开 `.torrent` 文件后，新建任务可以直接勾选文件。磁力链接可勾选「获取种子清单后先选文件」，清单就绪后从下载列表打开「选择文件」。BT 按分片传输，选中的文件可能与相邻文件共享边界分片。

从「设置 → BT Tracker」编辑全局补充列表，每行一个 HTTP、HTTPS 或 UDP Tracker。可直接导入 [ngosang/trackerslist 精选](https://github.com/ngosang/trackerslist) 或 [XIU2/TrackersListCollection 精选](https://github.com/XIU2/TrackersListCollection)。导入会与当前地址合并去重，点击「保存设置」生效。新建磁力或种子任务时可设置单任务补充列表，也可在未结束的任务详情中修改。

归流保留磁力链接和种子自带的 Tracker。补充列表默认在确认公开种子后生效。卡在「获取元数据」的公开磁力，可从任务详情勾选「用补充 Tracker 获取元数据」并保存。若没有可用列表，可先点「导入 ngosang 精选」。全局设置也可给无自带 Tracker 的磁力启用同样的查找方式。该功能会向所选 Tracker 提交磁力哈希。已确认的私有种子使用自带的 Tracker。

BT 默认监听 TCP 和 UDP `51413`，端口不可用时切换到临时端口，并在可用时监听 IPv6。设置里可以查看当前端口和 DHT 节点数，也可开启 UPnP 端口映射。归流会保存 DHT 路由表，供下次启动时复用节点。

## 远程下载

在「设置 → 远程下载」启用服务。默认端口为 `16800`，关闭局域网开关时仅监听本机。勾选局域网后，连接地址可使用该电脑在局域网或 VPN 上的 IPv4 地址。监听器使用 HTTP，服务默认关闭。需要跨网络时，可通过可信 VPN 访问。

用客户端配置页里的 RPC 地址、密钥连接。归流实现 [aria2 JSON-RPC](https://aria2.github.io/manual/en/html/aria2c.html#rpc-interface) 的常用 HTTP POST 方法，包括添加单条 HTTP(S)、FTP、FTPS 或磁力链接、上传 Base64 种子、查询和列出任务、暂停、继续、取消和查询全局状态。用 `system.listMethods` 可查看支持的方法。远程任务使用归流设置中的下载目录。

```powershell
$payload = @{
    jsonrpc = '2.0'
    id = 'add-1'
    method = 'aria2.addUri'
    params = @('token:这里填远程密钥', @('https://example.com/file.zip'))
} | ConvertTo-Json -Depth 5
Invoke-RestMethod -Method Post -Uri 'http://127.0.0.1:16800/jsonrpc' -ContentType 'application/json' -Body $payload
```

### 手机投递

启用远程服务和局域网连接，选中手机可访问的地址，点击「生成手机配对码」。扫码后可在手机浏览器提交链接、查看这台设备提交的任务。配对码五分钟内可用一次。手机会话有效期为 24 小时，引擎重启后需要重新配对。

在 Android 上，从扫码页面下载同包附带的「归流投递」助手，安装后扫码，在页面选择「在 Android 投递助手中配对」。之后可以从系统分享菜单把链接交给助手。iPhone 可以直接使用网页，网页也提供用「快捷指令」从分享菜单投递的配置提示。

## 下载预设

从「设置 → 下载预设」添加站点和后缀规则。HTTP(S) 下载匹配列表中第一条规则，例如 `github.com`、`zip` 保存到默认下载目录下的「软件」子目录。新建任务里手动指定的文件夹优先。启用 SHA-256 后，归流从同目录查找 `.sha256`、`.sha256sum` 或 `SHA256SUMS`，在任务详情标记通过、缺少校验文件或校验失败。

## 下载队列

从「下载管理 → 管理队列」创建队列，设置并发任务数、每天的派发时段和暂停状态。各队列共享全局并发上限，设置并发数为 0 时使用全局上限。派发须同时满足全局与队列的时段。暂停派发或超出时段时，进行中的任务继续下载。

新建任务时可指定队列，也可在任务详情移动等待中、已暂停等空闲任务。队列和任务归属会保存到下次启动。旧任务和经远程服务投递的任务归入默认队列。删除队列后，该队列的任务自动归入默认队列。

## FTP、镜像与站点登录

- 在「新建任务」粘贴文件地址即可添加匿名 FTP 或显式 FTPS 下载。服务器支持 SIZE、MDTM 和 REST 时，归流在确认大小和修改时间一致后继续传输。验证信息不足时从头传输。
- 单个 HTTP(S) 任务可展开「镜像与 SHA-256」，填入最多七个备用地址和文件的 SHA-256。归流在支持 Range 的同大小来源间分配分片，失败时尝试其他来源。下载后校验完整文件。
- 通过「设置 → 站点登录」保存 HTTP Basic 用户名和密码、HTTPS 会话 Cookie 或 FTPS 登录信息。填写带协议和端口的站点来源。Windows 使用当前账号加密保存，凭据仅用于精确匹配的 HTTPS 或 FTPS 来源。会话过期后可更新或删除。

## BT 做种

已完成的 BT 任务可从详情开始或停止做种。归流先校验本地分片，再向对等节点上传可用分片。做种状态和累计上传量会保存，启动后会继续用户已启用的做种。全局上传上限为 256 KiB/s。做种使用原来的 BT 下载目录。

## 界面语言和更新

在「设置 → 关于归流」可切换简体中文或 English。切换会重新加载桌面界面，下载由引擎继续处理。

「检查更新」读取 [GuiLiu 正式发行版](https://github.com/Wu-XiCheng/GuiLiu/releases/latest)，比较本机版本并提供 Windows x64 安装包下载。可选择启动时检查。GitHub 提供附件 SHA-256 时会校验，安装包由用户运行。

## 下载工具

- **离线站点镜像**。在「下载工具 → 离线镜像」填写入口、最大深度和文件数。归流沿同源链接抓取静态 HTML、样式表和支持的资源类型，遵守 robots.txt，并把已抓取的链接改为本地地址。完成后打开任务的 index.html。归流移除脚本和嵌入内容，交互式页面的功能取决于原站提供的静态内容。
- **远程 ZIP**。在「下载工具 → 压缩包预览」粘贴 ZIP 直链，也可从新建任务的「预览 ZIP」进入。支持 HTTP Range 的 ZIP 可先读取目录，再提取所选的无加密普通文件。归流校验条目的大小和 CRC32，在所选目录按文件名保存。
- **版本订阅**。输入公开 GitHub 仓库并选择附件平台。归流运行时每 30 分钟检查正式发行版，更新会标在侧栏。点击附件的「下载」入队，发行附件有 SHA-256 时会验证。
- **下载清单**。从下载管理导出所选 HTTP 任务，在另一台电脑导入。确认 URL 和相对路径后选择新的保存根目录。清单附有 SHA-256 时会验证下载内容。
- **找回文件**。在完成的单文件任务详情中选搜索目录，按大小和 SHA-256 匹配，确认后更新记录路径。旧记录可在原文件还在时手动登记指纹。
- **任务诊断**。任务行和详情展示队列等待、HTTP 错误、网络超时、等待磁盘写入和 BT 节点状态。信息不足时显示「等待数据」。

## 开发

前置：Node ≥ 20、Rust ≥ 1.90（含 MSVC 工具链）、Go ≥ 1.26。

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

# 剪贴板收件箱（需先安装最新包）：复制链接 → 在侧栏打开「下载收件箱」 → 新建任务

# 磁力/种子的端到端：起一个本机做种端，打印 magnet 与 peer 地址
pwsh -File scripts/build-engine.ps1
.\engine\bin\seedtool.exe -size 268435456 -port 52092 -rate 8
# 把输出的 magnet 与 127.0.0.1:52092 填进新建任务窗（或用 API 的 peers 字段）
```

`seedtool` 用 xorshift64 生成可复现的 payload，建种子、做种、打印 infoHash 与 sha256（`-save-torrent` 还会写一个 `.torrent` 文件给「选种子文件」入口用）。测试收尾时 anacrolix 偶发一行 `error closing storage: setting piece completion batch: database not open`，是它内部关闭顺序的噪音，不影响结果。

`range_server.py` 通过 1 MiB 块合成响应，可用 `--rate` 限速，便于观察暂停和续传。

## 打包

Windows 安装包需要附带 Android 投递助手时，在构建引擎前运行 `pwsh -File scripts/build-phone.ps1`。需要 JDK、Android SDK Platform 35 和 Build Tools 35.0.0。脚本用本机构建证书签名 APK，随后 Go 引擎把 APK 与手机网页一起嵌入安装包。

```powershell
pwsh -File scripts/build-engine.ps1
npm run tauri:build                   # 产出 src-tauri/target/release/bundle/nsis/*.exe
```

安装包内含下载引擎和 `browser-extension/`。引擎随软件启动和退出。交互安装会询问是否打开扩展安装指引，静默安装只部署文件。

扩展发布到应用商店后，可在打包时设置 `GUILIU_CHROME_EXTENSION_ID` 或 `GUILIU_EDGE_EXTENSION_ID`，使用对应商店分配的 ID。设置页会打开商店详情，由浏览器确认添加。

运行 `pwsh -File scripts/prepare-release.ps1` 可执行发版预检。脚本检查版本、运行引擎和桌面测试、构建安装包、核对安装包内的引擎和扩展，并生成 `SHA256SUMS`。输出位于 `.tools/releases/`。需要 7-Zip 和上面的 Android 构建环境。传入 `-LegacyEngine <0.7.1 引擎绝对路径>` 可加入跨版本断点恢复测试。

## 状态

0.7.0 可用：分片并发下载、暂停/继续、取消、重试、崩溃恢复、打开文件/打开位置、拖入或粘贴链接、一次粘贴多行批量建任务、剪贴板监视（复制直链即弹新建任务，可关）、新建任务弹窗（探测大小与文件名、改保存目录、连接数、优先级）、原生目录选择器、总览 / 下载管理 / 设置 三块导航、列表多选批量暂停/继续/移除/改优先级、全局限速（即时生效）、队列优先级调度、浏览器扩展接管下载、按类型分目录、站点级限速、全部完成后关机/休眠（可取消）、任务详情（含分段明细）、队列拖拽排序、**页头「+」入口与磁力/种子下载**、SSE 实时刷新、无边框自绘标题栏。

实测（本机，Windows 11 x64）：引擎峰值常驻内存 22 MB；空载 release 版壳 28–30 MB + 引擎 16.5 MB；WebView2 渲染进程另占约 120 MB（系统组件，不属于应用自有开销）。限速 500 KB/s 时 8 连接合计稳定在 500 KiB/s（512,960 B/s），改回不限速后 3 秒内回到 15 MB/s；站点限速 4000 KB/s 时 `127.0.0.1` 的 8 连接合计约 4.02 MB/s；开启分类后 `.mp4` 落到 `…\GuiLiu\视频\demo.mp4`；全部任务完成时底部弹「59 秒后关机」，点取消后倒计时消失、关机未执行；拖最后一行到首行后队列位置与 API 返回顺序同步改写；磁力任务 256 MiB @ 8 MiB/s 从本机做种端拉完，落盘字节数与 sha256 与做种端逐字节一致；建过种子任务后引擎常驻从 16.9 MB 涨到 35.2 MB。

0.7.1 新增 BT 文件选择、HLS/DASH 点播下载与合并、主流视频网站的页面识别、下载收件箱、断点换链、下载预设和手机投递。

0.8.0 新增多队列独立调度。

0.9.0 新增离线站点镜像、HTTP 多源下载、FTP/FTPS、站点登录管理、可点击的 Windows 通知、中英文桌面界面、BT 做种和正式发行版更新检查。

0.9.1 改用 Windows 原生剪贴板读取，支持自定义 HTTP(S) 下载 User-Agent，并根据源站响应自动选择分片或单连接。分片停滞后可从已写入的位置重试。此版也补充了跨版本续传测试和自动化发版预检。

0.9.2 完善浏览器下载接管：扩展可传递 Cookie、Referer、User-Agent 与 Authorization 等请求会话信息，接管前先验证请求以避免误取消；Windows 支持手动配置系统代理。BT 下载支持 Tracker 即时发现、停滞 DHT 重查，下载期间允许限速上传以交换分片。

## 版本

`package.json`、`src-tauri/Cargo.toml`、`src-tauri/tauri.conf.json`、`extension/manifest.json` 四处同步，`scripts/build-engine.ps1` 会把版本注入引擎二进制。发版时先 `scripts/set-version.ps1 -Version x.y.z` 改齐，再跑一次不带参数的校验一致性。

## 许可证

MIT
