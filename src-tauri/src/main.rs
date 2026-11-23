#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::io::{BufRead, BufReader};
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::mpsc;
use std::sync::Mutex;
use std::time::Duration;

use serde::Serialize;
use tauri::{Manager, RunEvent, State};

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

#[tauri::command]
fn engine_info(state: State<'_, EngineHandle>) -> EngineInfo {
    state.info.clone()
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

fn main() {
    tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .setup(|app| {
            let handle = app.handle().clone();
            let (info, child) = spawn_engine(&handle)
                .map_err(|e| -> Box<dyn std::error::Error> { e.into() })?;
            app.manage(EngineHandle {
                info,
                child: Mutex::new(Some(child)),
            });
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![engine_info])
        .build(tauri::generate_context!())
        .expect("failed to build the Tauri application")
        .run(|app, event| {
            if let RunEvent::Exit = event {
                if let Some(state) = app.try_state::<EngineHandle>() {
                    if let Ok(mut guard) = state.child.lock() {
                        if let Some(mut child) = guard.take() {
                            let _ = child.kill();
                            let _ = child.wait();
                        }
                    }
                }
            }
        });
}
