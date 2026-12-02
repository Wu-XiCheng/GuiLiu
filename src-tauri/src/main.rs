#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::io::{BufRead, BufReader, Write};
use std::net::{SocketAddr, TcpStream};
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::mpsc;
use std::sync::Mutex;
use std::time::{Duration, Instant};

use serde::Serialize;
use tauri::menu::{Menu, MenuItem, PredefinedMenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Emitter, Manager, RunEvent, State, WindowEvent};
use tauri_plugin_notification::NotificationExt;

const TRAY_ID: &str = "guiliu";

#[cfg(windows)]
mod autostart;
#[cfg(windows)]
mod browser_setup;
#[cfg(windows)]
mod clipboard;

/// What the frontend needs to talk to the sidecar.
#[derive(Clone, Serialize)]
struct EngineInfo {
    port: u16,
    token: String,
}

struct EngineHandle {
    info: EngineInfo,
    child: Mutex<Option<Child>>,
}

fn stop_engine(info: &EngineInfo, child: &mut Child) {
    let socket = SocketAddr::from(([127, 0, 0, 1], info.port));
    let timeout = Duration::from_millis(200);
    if let Ok(mut stream) = TcpStream::connect_timeout(&socket, timeout) {
        let _ = stream.set_write_timeout(Some(timeout));
        let request = format!(
            "POST /api/shutdown HTTP/1.1\r\nHost: {socket}\r\nX-Guiliu-Token: {}\r\nConnection: close\r\nContent-Length: 0\r\n\r\n",
            info.token
        );
        if stream.write_all(request.as_bytes()).is_ok() {
            let deadline = Instant::now() + Duration::from_secs(3);
            while Instant::now() < deadline {
                match child.try_wait() {
                    Ok(Some(_)) => return,
                    Ok(None) => std::thread::sleep(Duration::from_millis(40)),
                    Err(_) => break,
                }
            }
        }
    }
    let _ = child.kill();
    let _ = child.wait();
}

#[derive(Default)]
struct WindowActions(Mutex<Vec<&'static str>>);

#[tauri::command]
fn take_window_actions(state: State<'_, WindowActions>) -> Vec<&'static str> {
    std::mem::take(&mut *state.0.lock().unwrap_or_else(|err| err.into_inner()))
}

#[tauri::command]
fn engine_info(state: State<'_, EngineHandle>) -> EngineInfo {
    state.info.clone()
}

/// Enables or disables the clipboard watcher; the setting lives in the UI.
#[tauri::command]
fn set_clipboard_watch(enabled: bool, suffixes: Option<Vec<String>>) -> Result<(), String> {
    #[cfg(windows)]
    return clipboard::configure(enabled, suffixes);
    #[cfg(not(windows))]
    {
        let _ = (enabled, suffixes);
        Ok(())
    }
}

#[cfg(windows)]
#[tauri::command]
fn copy_task_text(window: tauri::WebviewWindow, value: String) -> Result<(), String> {
    let hwnd = window.hwnd().map_err(|err| err.to_string())?;
    clipboard::write_text(hwnd.0, &value).map_err(|err| err.to_string())
}

#[cfg(windows)]
#[tauri::command]
async fn paste_task_text() -> Result<Option<String>, String> {
    tauri::async_runtime::spawn_blocking(|| {
        let mut result = clipboard::read_clipboard_text();
        for _ in 0..4 {
            if result.is_ok() {
                break;
            }
            std::thread::sleep(Duration::from_millis(20));
            result = clipboard::read_clipboard_text();
        }
        result.map_err(|err| err.to_string())
    })
    .await
    .map_err(|err| err.to_string())?
}

#[cfg(windows)]
#[tauri::command]
fn get_autostart() -> Result<bool, String> {
    autostart::enabled().map_err(|err| err.to_string())
}

#[cfg(windows)]
#[tauri::command]
fn set_autostart(enabled: bool) -> Result<(), String> {
    autostart::set_enabled(enabled).map_err(|err| err.to_string())
}

#[tauri::command]
fn play_download_sound(succeeded: bool) {
    #[cfg(windows)]
    {
        #[link(name = "user32")]
        extern "system" {
            fn MessageBeep(kind: u32) -> i32;
        }
        unsafe { MessageBeep(if succeeded { 0x40 } else { 0x10 }) };
    }
    #[cfg(not(windows))]
    let _ = succeeded;
}

#[tauri::command]
fn show_main_window(app: AppHandle) -> tauri::Result<()> {
    if let Some(window) = app.get_webview_window("main") {
        window.show()?;
        if window.is_minimized()? {
            window.unminimize()?;
        }
        window.set_focus()?;
    }
    Ok(())
}

#[tauri::command]
fn notify_download(
    app: AppHandle,
    job_id: Option<String>,
    title: String,
    body: String,
) -> Result<(), String> {
    let mut notification = app
        .notification()
        .builder()
        .title(title)
        .body(body)
        .silent();
    if let Some(id) = job_id {
        notification = notification.extra("jobId", id);
    }
    notification.show().map_err(|err| err.to_string())
}

#[tauri::command]
fn open_official_releases() -> Result<(), String> {
    const URL: &str = "https://github.com/Wu-XiCheng/GuiLiu/releases/latest";
    #[cfg(windows)]
    let mut command = {
        let mut command = Command::new("rundll32.exe");
        command.args(["url.dll,FileProtocolHandler", URL]);
        command
    };
    #[cfg(target_os = "macos")]
    let mut command = {
        let mut command = Command::new("open");
        command.arg(URL);
        command
    };
    #[cfg(not(any(windows, target_os = "macos")))]
    let mut command = {
        let mut command = Command::new("xdg-open");
        command.arg(URL);
        command
    };
    command.spawn().map(|_| ()).map_err(|err| err.to_string())
}

#[tauri::command]
fn set_desktop_language(app: AppHandle, english: bool) -> Result<(), String> {
    if let Some(tray) = app.tray_by_id(TRAY_ID) {
        let menu = tray_menu(&app, english).map_err(|err| err.to_string())?;
        tray.set_menu(Some(menu)).map_err(|err| err.to_string())?;
        tray.set_tooltip(Some(if english {
            "GuiLiu Downloader"
        } else {
            "归流下载器"
        }))
        .map_err(|err| err.to_string())?;
    }
    if let Some(window) = app.get_webview_window("main") {
        window
            .set_title(if english { "GuiLiu" } else { "归流" })
            .map_err(|err| err.to_string())?;
    }
    Ok(())
}

fn tray_menu(app: &AppHandle, english: bool) -> tauri::Result<Menu<tauri::Wry>> {
    let label = |zh, en| if english { en } else { zh };
    let item = |id: &'static str, label| MenuItem::with_id(app, id, label, true, None::<&str>);
    let open = item("show", label("打开归流", "Open GuiLiu"))?;
    let new_task = item("new-task", label("新建任务…", "New download…"))?;
    let downloads = item("downloads", label("下载管理", "Downloads"))?;
    let inbox = item("inbox", label("下载收件箱", "Download inbox"))?;
    let clipboard = item(
        "clipboard-settings",
        label("剪贴板监听设置…", "Clipboard settings…"),
    )?;
    let queue_divider = PredefinedMenuItem::separator(app)?;
    let start_queue = item("start-queue", label("恢复全部派发", "Resume all dispatch"))?;
    let pause_queue = item("pause-queue", label("暂停全部派发", "Pause all dispatch"))?;
    let pause_all = item("pause-all", label("暂停全部任务", "Pause all downloads"))?;
    let quit_divider = PredefinedMenuItem::separator(app)?;
    let quit = item("quit", label("退出归流", "Quit GuiLiu"))?;
    Menu::with_items(
        app,
        &[
            &open,
            &new_task,
            &downloads,
            &inbox,
            &clipboard,
            &queue_divider,
            &start_queue,
            &pause_queue,
            &pause_all,
            &quit_divider,
            &quit,
        ],
    )
}

fn install_tray(app: &AppHandle) -> tauri::Result<()> {
    let menu = tray_menu(app, false)?;
    let mut tray = TrayIconBuilder::with_id(TRAY_ID)
        .tooltip("归流下载器")
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| match event.id().as_ref() {
            "show" => {
                let _ = show_main_window(app.clone());
            }
            "quit" => app.exit(0),
            "new-task" => forward_window_action(app, "new-task", true),
            "downloads" => forward_window_action(app, "downloads", true),
            "inbox" => forward_window_action(app, "inbox", true),
            "clipboard-settings" => forward_window_action(app, "clipboard-settings", true),
            "start-queue" => forward_window_action(app, "start-queue", false),
            "pause-queue" => forward_window_action(app, "pause-queue", false),
            "pause-all" => forward_window_action(app, "pause-all", false),
            _ => {}
        })
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                let _ = show_main_window(tray.app_handle().clone());
            }
        });
    if let Some(icon) = app.default_window_icon() {
        tray = tray.icon(icon.clone());
    }
    tray.build(app)?;
    Ok(())
}

fn forward_window_action(app: &AppHandle, action: &'static str, visible: bool) {
    if visible {
        let _ = show_main_window(app.clone());
    }
    // Keep actions selected before the WebView installs its event listener.
    let state = app.state::<WindowActions>();
    state
        .0
        .lock()
        .unwrap_or_else(|err| err.into_inner())
        .push(action);
    let _ = app.emit("window-actions", ());
}

fn engine_exe(app: &tauri::AppHandle) -> PathBuf {
    if cfg!(debug_assertions) {
        // tauri dev runs the binary from src-tauri; the engine is built by
        // scripts/build-engine.ps1 into engine/bin before starting.
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("..")
            .join("engine")
            .join("bin")
            .join("guiliu-engine.exe")
    } else {
        app.path()
            .resource_dir()
            .map(|d| d.join("engine").join("guiliu-engine.exe"))
            .unwrap_or_default()
    }
}

fn spawn_engine(app: &tauri::AppHandle) -> Result<(EngineInfo, Child), String> {
    let exe = engine_exe(app);
    if !exe.is_file() {
        return Err(format!(
            "engine binary missing at {} — run scripts/build-engine.ps1 first",
            exe.display()
        ));
    }
    let data_dir = app
        .path()
        .app_data_dir()
        .map_err(|e| format!("app data dir: {e}"))?;
    std::fs::create_dir_all(&data_dir).map_err(|e| format!("create data dir: {e}"))?;

    let mut cmd = Command::new(&exe);
    cmd.arg("--data-dir")
        .arg(&data_dir)
        .arg("--parent-pid")
        .arg(std::process::id().to_string())
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::inherit());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        cmd.creation_flags(CREATE_NO_WINDOW);
    }

    let mut child = cmd.spawn().map_err(|e| format!("spawn engine: {e}"))?;
    let stdout = child
        .stdout
        .take()
        .ok_or_else(|| "engine stdout unavailable".to_string())?;

    // The first stdout line is the handshake; everything after it is drained so
    // the engine can never block on a full pipe.
    let (tx, rx) = mpsc::channel::<String>();
    std::thread::spawn(move || {
        let mut reader = BufReader::new(stdout);
        let mut line = String::new();
        if reader.read_line(&mut line).is_ok() {
            let _ = tx.send(line);
        }
        let mut sink = String::new();
        while matches!(reader.read_line(&mut sink), Ok(n) if n > 0) {
            sink.clear();
        }
    });

    let line = rx
        .recv_timeout(Duration::from_secs(10))
        .map_err(|_| "engine did not report ready within 10s".to_string())?;
    let mut parts = line.split_whitespace();
    if parts.next() != Some("GLD_READY") {
        return Err(format!("unexpected engine handshake: {line:?}"));
    }
    let port: u16 = parts
        .next()
        .ok_or_else(|| "handshake is missing the port".to_string())?
        .parse()
        .map_err(|_| "handshake port is not a number".to_string())?;
    let token = parts
        .next()
        .ok_or_else(|| "handshake is missing the token".to_string())?
        .to_string();
    Ok((EngineInfo { port, token }, child))
}

/// Windows still paints a one-pixel frame around a frameless window, and with a
/// light theme that frame is near-white — a bright hairline sitting on top of
/// our dark title bar. Repaint it in the title bar colour so the shell reads as
/// one piece. Unsupported on older Windows, where the call simply fails.
#[cfg(windows)]
fn paint_window_frame(window: &tauri::WebviewWindow) {
    #[link(name = "dwmapi")]
    extern "system" {
        fn DwmSetWindowAttribute(
            hwnd: *mut core::ffi::c_void,
            attr: u32,
            value: *const core::ffi::c_void,
            size: u32,
        ) -> i32;
    }

    // COLORREF uses 0x00BBGGRR. Match the app's navy navigation rail.
    const DWMWA_BORDER_COLOR: u32 = 34;
    const DWMWA_CAPTION_COLOR: u32 = 35;
    const FRAME: u32 = 0x002D_2014;

    if let Ok(hwnd) = window.hwnd() {
        let raw = hwnd.0 as *mut core::ffi::c_void;
        unsafe {
            for attr in [DWMWA_BORDER_COLOR, DWMWA_CAPTION_COLOR] {
                let _ = DwmSetWindowAttribute(
                    raw,
                    attr,
                    &FRAME as *const u32 as *const core::ffi::c_void,
                    std::mem::size_of::<u32>() as u32,
                );
            }
        }
    }
}

fn main() {
    let context = tauri::generate_context!();
    #[cfg(windows)]
    let (context, start_in_tray) = {
        let mut context = context;
        let start_in_tray = std::env::args_os().any(|arg| arg == autostart::TRAY_ARG);
        if start_in_tray {
            if let Some(window) = context
                .config_mut()
                .app
                .windows
                .iter_mut()
                .find(|window| window.label == "main")
            {
                window.visible = false;
            }
        }
        (context, start_in_tray)
    };
    let builder = tauri::Builder::default();
    // Register this before setup can start the clipboard watcher and engine.
    #[cfg(windows)]
    let builder = builder.plugin(tauri_plugin_single_instance::init(|app, args, _| {
        if args.iter().any(|arg| arg == browser_setup::SETUP_ARG) {
            forward_window_action(app, "browser-setup", true);
        } else if !args.iter().any(|arg| arg == autostart::TRAY_ARG) {
            let _ = show_main_window(app.clone());
        }
    }));

    builder
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_notification::init())
        .manage(WindowActions::default())
        .setup(move |app| {
            #[cfg(windows)]
            {
                if let Some(window) = app.get_webview_window("main") {
                    paint_window_frame(&window);
                }
                clipboard::spawn(app.handle().clone());
                if std::env::args_os().any(|arg| arg == browser_setup::SETUP_ARG) {
                    forward_window_action(app.handle(), "browser-setup", true);
                }
            }
            let handle = app.handle().clone();
            let notification_app = handle.clone();
            app.notification().on_action(move |action| {
                if action.action_id() != "tap" {
                    return;
                }
                forward_window_action(&notification_app, "downloads", true);
                if let Some(id) = action
                    .notification()
                    .and_then(|item| item.extra().get("jobId"))
                    .and_then(serde_json::Value::as_str)
                {
                    let _ = notification_app.emit("notification-job", id);
                }
            })?;
            let (info, child) =
                spawn_engine(&handle).map_err(|e| -> Box<dyn std::error::Error> { e.into() })?;
            app.manage(EngineHandle {
                info,
                child: Mutex::new(Some(child)),
            });
            if let Err(err) = install_tray(&handle) {
                eprintln!("guiliu: tray unavailable: {err}");
                #[cfg(windows)]
                if start_in_tray {
                    let _ = show_main_window(handle);
                }
            }
            Ok(())
        })
        .on_window_event(|window, event| {
            if let WindowEvent::CloseRequested { api, .. } = event {
                if window.label() == "main"
                    && window.app_handle().tray_by_id(TRAY_ID).is_some()
                    && window.hide().is_ok()
                {
                    api.prevent_close();
                }
            }
        })
        .invoke_handler(tauri::generate_handler![
            engine_info,
            take_window_actions,
            #[cfg(windows)]
            browser_setup::browser_extension_setup,
            #[cfg(windows)]
            browser_setup::open_browser_extension_setup,
            set_clipboard_watch,
            #[cfg(windows)]
            copy_task_text,
            #[cfg(windows)]
            paste_task_text,
            play_download_sound,
            notify_download,
            open_official_releases,
            set_desktop_language,
            #[cfg(windows)]
            get_autostart,
            #[cfg(windows)]
            set_autostart,
            show_main_window
        ])
        .build(context)
        .expect("failed to build the Tauri application")
        .run(|app, event| {
            if let RunEvent::Exit = event {
                if let Some(state) = app.try_state::<EngineHandle>() {
                    if let Ok(mut guard) = state.child.lock() {
                        if let Some(mut child) = guard.take() {
                            stop_engine(&state.info, &mut child);
                        }
                    }
                }
            }
        });
}
