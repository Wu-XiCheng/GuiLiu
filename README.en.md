# GuiLiu

[简体中文](README.md) · **English**

GuiLiu is a Windows download manager with parallel HTTP downloads, BitTorrent, browser integration, and LAN handoff from your phone. It uses a Tauri 2 shell, a Vite and TypeScript frontend, and a Go download engine. The desktop interface is available in Simplified Chinese and English.

[![Latest release](https://img.shields.io/github/v/release/Wu-XiCheng/GuiLiu)](https://github.com/Wu-XiCheng/GuiLiu/releases/latest)
![Engine](https://img.shields.io/badge/engine-Go%201.26-00add8)
![Desktop shell](https://img.shields.io/badge/shell-Tauri%202-24c8db)

![GuiLiu desktop overview in v0.7.0](docs/screenshot-0.7.0.png)

## Install

Open the [latest release](https://github.com/Wu-XiCheng/GuiLiu/releases/latest) and choose an asset.

| Asset | Use |
| --- | --- |
| `GuiLiu-<version>-windows-x64-setup.exe` | Windows x64 installer with the download engine and the Chrome and Edge extension |
| `GuiLiu-Share-<version>-android.apk` | Optional Android companion that sends shared links to your desktop over the LAN |

## Features

- **Parallel downloads and resume.** Split HTTP downloads into ranges, track each segment, and resume after a restart. Replace expired links and reuse downloaded bytes after the engine verifies that both links serve the same file.
- **Download inbox and browser integration.** Collect supported links from the clipboard, deduplicate them, and add them in batches. The extension can hand off supported browser downloads or offer controls next to web media and files.
- **Queues and scheduling.** Organize tasks into queues with their own concurrency limits, daily dispatch windows, and pause controls. Filter by queue, move tasks from their details, and drag rows to change dispatch order. Schedule individual tasks and set global and per-site transfer limits.
- **Desktop controls.** GuiLiu keeps running in the system tray when the window closes. It can start there at sign-in and play a sound when a task succeeds or fails. Optional actions after the queue finishes include sleep and shutdown, with a 60-second cancellation window.
- **BitTorrent.** Add magnet links or `.torrent` files, select individual files, import additional trackers, and inspect peer and DHT status.
- **Media downloads.** Download HLS and DASH streams and resolve supported video pages. GuiLiu can merge audio and video into the finished file.
- **Download organization.** Filter tasks by category or status, search by keyword, sort files into category folders, and import or export links. Link templates such as `part[01:10].zip` expand into numbered URLs.
- **FTP and mirrored downloads.** Download files over anonymous FTP or explicit FTPS. Use multiple HTTP(S) sources and verify the finished file against its SHA-256.
- **Desktop notifications.** Separately enable completion and failure notifications. Click a notification while GuiLiu is running to open the download.
- **Remote downloads.** Use aria2-compatible JSON-RPC or pair a phone by scanning a QR code. Android users can send links through the system share menu with the companion app.

## Architecture

```mermaid
flowchart TB
    UI["Tauri window (WebView2)<br/>Vite + TypeScript"]
    Rust["Rust shell (src-tauri)"]

    subgraph Engine["Go download engine"]
        Main["engine/cmd/guiliu-engine"]
        API["api<br/>Routing, authentication, CORS, SSE"]
        Download["download<br/>Manager → Job → parallel ranges → WriteAt"]
        Config["config<br/>settings.json"]
        BT["bittorrent<br/>anacrolix/torrent starts on demand"]
        Watch["procwatch<br/>Stops the engine when the parent exits"]

        Main --> API
        Main --> Watch
        API --> Download
        API --> Config
        Download --> BT
    end

    UI -->|"invoke('engine_info')"| Rust
    UI -->|"Local HTTP / SSE with a session token"| API
    Rust -->|"Starts and stops the sidecar"| Main
    Main -->|"Returns the port and token through stdout"| Rust
```

The desktop API listens on a random loopback port. The engine sends `GLD_READY <port> <token>` to the shell at startup. The frontend uses the token to authenticate HTTP requests and the SSE event stream. Local HTTP also lets developers debug the frontend in a regular browser.

GuiLiu stores application data in `%APPDATA%\com.guiliu.downloader`.

| Path | Contents |
| --- | --- |
| `settings.json` | Download folders, connection and queue limits, proxy, categories, presets, and completion behavior |
| `jobs/<id>.json` | Task metadata, resume offsets, and queue position, written atomically |
| `releases.json` | GitHub release subscriptions and their last check results |

The engine uses a shared token bucket for the global bandwidth cap, with per-site buckets for tighter limits. If a server ignores HTTP Range, a regular HTTP task can fall back to a single stream. The BitTorrent client starts with the first torrent task and shares connections and DHT state across tasks.

## Browser extension

The Windows installer bundles an MV3 extension for Chrome and Edge. Open **Browser Extension** (浏览器扩展) in GuiLiu's settings to find the extension folder.

1. Open the browser's extensions page, enable **Developer mode**, and select **Load unpacked**.
2. Choose the installed `browser-extension` folder. For development, choose the repository's `extension/` directory.
3. Click a supported download link to open the GuiLiu confirmation window. You can also use the extension's toolbar to collect and send multiple resources from the current page.

Reload the extension and refresh open pages after updating the files in the same folder. The extension can filter by extension, site, and URL. You can set exact suffixes such as `tar.gz`, use `*.example.com` for a site and its subdomains, or append `*` to a URL prefix.

Automatic handoff applies to eligible HTTP(S) GET downloads. The extension pauses the browser's transfer while GuiLiu accepts the request. If GuiLiu is unavailable, the browser continues the transfer. Links and filenames go to `http://127.0.0.1:17890/ingest`. Downloads that depend on the browser's login session may need to stay in the browser.

If a temporary link expires, click the original download again. When GuiLiu finds one matching failed task, it offers **Verify and resume** (验证并继续). The engine checks the final host and path, size, strong ETag, and actual range response before reusing the partial file.

## Media downloads

GuiLiu recognizes HLS (`.m3u8`), DASH (`.mpd`), and supported video pages from Bilibili, YouTube, Vimeo, and Dailymotion. The browser can send the page or media URL, or you can paste a public on-demand media link directly.

Install [yt-dlp](https://github.com/yt-dlp/yt-dlp/releases) and [FFmpeg](https://ffmpeg.org/download.html) for media tasks. YouTube typically also needs a compatible Node.js or Deno runtime. Put the tools on your PATH or in `%LOCALAPPDATA%\GuiLiuMedia\bin`. **Settings → Media Downloads** (设置 → 媒体下载) reports which tools GuiLiu found. Availability for restricted media depends on the site and the installed tools.

## BitTorrent

Choose files when opening a `.torrent`. For a magnet link, enable file selection after metadata loads, then choose **Select files** in the task list. Torrent pieces can span adjacent files.

In **Settings → BT Trackers** (设置 → BT Tracker), add HTTP, HTTPS, or UDP trackers one per line. You can import [ngosang's best tracker list](https://github.com/ngosang/trackerslist) or the [XIU2 collection](https://github.com/XIU2/TrackersListCollection). Imported addresses are merged and deduplicated. Individual tasks can have additional trackers as well.

Torrent and magnet links retain their original trackers. Supplementary trackers are used for public torrents. You can opt in to using them for metadata lookup on a public magnet link, which sends the magnet hash to those trackers. Confirmed private torrents use their own trackers.

BitTorrent listens on TCP and UDP port `51413` by default, uses a temporary port when needed, and can use IPv6 and optional UPnP mapping. The settings page shows the active port and DHT node count. GuiLiu saves the DHT routing table for future sessions.

## Remote downloads

Enable **Remote Download** (远程下载) in settings. The service starts disabled. When enabled, it listens on loopback at HTTP port `16800` by default. Enable LAN access to connect through the desktop's LAN or VPN IPv4 address.

GuiLiu implements common [aria2 JSON-RPC](https://aria2.github.io/manual/en/html/aria2c.html#rpc-interface) methods over HTTP POST, including adding a URI or uploading a Base64-encoded torrent, listing tasks, and pausing, resuming, or canceling downloads. To check the methods available, call `system.listMethods`.

```powershell
$payload = @{
    jsonrpc = '2.0'
    id = 'add-1'
    method = 'aria2.addUri'
    params = @('token:YOUR_REMOTE_SECRET', @('https://example.com/file.zip'))
} | ConvertTo-Json -Depth 5
Invoke-RestMethod -Method Post -Uri 'http://127.0.0.1:16800/jsonrpc' -ContentType 'application/json' -Body $payload
```

### Send downloads from your phone

Enable the remote service and LAN access, select an address your phone can reach, and generate a pairing QR code. The code expires after five minutes and can be used once. The phone can submit links and see the progress of its own submissions. Sessions last 24 hours and reset when the engine restarts.

On Android, install the companion APK and select **Open in the Android companion** on the pairing page. After pairing, the Android share menu can send links to GuiLiu. On iPhone, use the browser page or follow its instructions to configure an Apple Shortcut for the share menu.

## Download presets

Add site and suffix rules under **Settings → Download Presets** (设置 → 下载预设). The first matching rule applies to HTTP(S) tasks. For example, a rule for `github.com` and `zip` can send release archives to a `Software` subfolder. A destination you specify for a new task takes priority.

Preset SHA-256 verification looks for `.sha256`, `.sha256sum`, or `SHA256SUMS` next to the remote file. Task details report whether verification passed, failed, or could not find a checksum.

## Download tools

- **Offline site mirror.** Capture same-origin static pages and supported assets under a link depth and file limit. GuiLiu follows robots.txt and rewrites saved links. Open index.html from the completed download.
- **Remote ZIP preview.** Open a ZIP URL whose server supports HTTP Range and select individual unencrypted files. GuiLiu reads the archive directory, extracts the selected entries into the chosen folder, and checks their size and CRC32.
- **GitHub release subscriptions.** Watch public repositories and filter assets by platform. GuiLiu checks stable releases every 30 minutes while it is running. Select an asset to queue it for download. GuiLiu verifies its SHA-256 when one is available.
- **Download collections.** Export selected HTTP tasks to a reusable JSON file with filenames, relative folders, URLs, and any recorded SHA-256 values. Import the file on another computer and choose a new download root.
- **File recovery.** Search a folder by file size and SHA-256 to reconnect a completed task to a moved or renamed file. For older tasks, record the fingerprint while the original file is still available.
- **Task diagnostics.** See queue waits, HTTP errors, timeouts, disk write waits, and BT peer status in the task list and details. The task details also show endpoints, destination, size, connections, timing, and progress by segment.

## Download queues

GuiLiu 0.8.0 adds independent download queues. Open **Downloads → Manage queues** to add or edit one. All queues share the global concurrency limit and dispatch window. A queue that is paused or outside its own window stops starting new tasks while current transfers continue. Existing tasks and remote submissions use the default queue. Deleting a queue transfers its tasks to the default queue.

## Transfers, sign-ins and updates

For a single HTTP(S) download, expand **Mirrors and SHA-256** and enter the expected digest and up to seven additional URLs. GuiLiu distributes ranges across compatible sources, tries other sources when a range fails, and verifies the final file. FTP resumes when the server supports SIZE, MDTM and REST and the recorded file identity still matches.

In **Settings → Site sign-ins**, save HTTPS Basic credentials, an HTTPS session cookie, or credentials for explicit FTPS. Credentials are encrypted for your Windows account and sent only to the exact HTTPS or FTPS origin you entered.

For a completed BitTorrent download, start or stop seeding from its details. GuiLiu verifies available pieces locally before uploading, saves your choice across restarts, and limits aggregate upload to 256 KiB/s.

In **Settings → About GuiLiu**, choose the desktop language and check [official GuiLiu releases](https://github.com/Wu-XiCheng/GuiLiu/releases/latest). You can enable startup checks and queue the Windows x64 installer for a newer release. GuiLiu uses GitHub's SHA-256 digest when one is published. Run the downloaded installer to apply an update.

## Develop

Use Node.js 20 or newer, Rust 1.90 or newer with the MSVC toolchain, and Go 1.26 or newer.

```powershell
npm ci
$env:GUILIU_GO = (Get-Command go).Source
pwsh -File scripts/build-engine.ps1
npm run tauri:dev
```

For browser-only development, run `npm run dev` and start the engine in a separate terminal.

```powershell
.\engine\bin\guiliu-engine.exe --data-dir .\dev-data
```

Take the port and token from its `GLD_READY` line and open `http://127.0.0.1:1420/?port=<port>&token=<token>`.

## Test

```powershell
pwsh -File scripts/test-engine.ps1
pwsh -File scripts/smoke-engine.ps1
node scripts/test-capture-rules.mjs
node scripts/test-media-capture.mjs
```

To test recovery after the engine exits during a transfer, start `python scripts/range_server.py 8899 100 --rate 2000000`, then run `pwsh -File scripts/test-resume-restart.ps1` in another terminal. For a seeded BitTorrent transfer, run `seedtool.exe -size 268435456 -port 52092 -rate 8` and add its magnet link and peer address to the new task.

## Package

To include the Android companion, build it with `pwsh -File scripts/build-phone.ps1` before building the Go engine. The script needs a JDK, Android SDK Platform 35, and Build Tools 35.0.0. It signs the APK with a local build certificate and the Go engine embeds it with the phone pairing page.

```powershell
pwsh -File scripts/build-engine.ps1
npm run tauri:build -- --bundles nsis
```

The NSIS installer appears in `src-tauri/target/release/bundle/nsis/`. It includes the Go engine and the `browser-extension/` folder. Interactive installation can open the extension setup guide. If a store build is available, set `GUILIU_CHROME_EXTENSION_ID` or `GUILIU_EDGE_EXTENSION_ID` at packaging time to link that browser to its store listing.

Use `scripts/set-version.ps1 -Version x.y.z` to synchronize the version across `package.json`, `src-tauri/Cargo.toml`, `src-tauri/tauri.conf.json`, and `extension/manifest.json`. Run the script again without arguments to check the versions before building a release.

Run `pwsh -File scripts/prepare-release.ps1` to check versions, run the tests, build both packages, verify the embedded engine and extension, and write `SHA256SUMS` under `.tools/releases/`. The script uses 7-Zip and the Android build setup above. Pass `-LegacyEngine <path-to-0.7.1-engine>` to include the upgrade and resume test.

## License

MIT
