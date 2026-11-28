use std::env;
use std::path::PathBuf;
use std::process::Command;

use serde::{Deserialize, Serialize};
use tauri::{AppHandle, Manager};
use winreg::enums::{HKEY_CURRENT_USER, HKEY_LOCAL_MACHINE, KEY_READ, KEY_WOW64_32KEY};
use winreg::RegKey;

pub const SETUP_ARG: &str = "--browser-extension-setup";

#[derive(Clone, Copy, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Browser {
    Chrome,
    Edge,
}

impl Browser {
    fn name(self) -> &'static str {
        match self {
            Self::Chrome => "Chrome",
            Self::Edge => "Edge",
        }
    }

    fn executable(self) -> Option<PathBuf> {
        let (rel, file) = match self {
            Self::Chrome => (r"Google\Chrome\Application\chrome.exe", "chrome.exe"),
            Self::Edge => (r"Microsoft\Edge\Application\msedge.exe", "msedge.exe"),
        };
        let app_path = format!(r"Software\Microsoft\Windows\CurrentVersion\App Paths\{file}");
        for (root, access) in [
            (HKEY_CURRENT_USER, KEY_READ),
            (HKEY_LOCAL_MACHINE, KEY_READ),
            (HKEY_LOCAL_MACHINE, KEY_READ | KEY_WOW64_32KEY),
        ] {
            let path = RegKey::predef(root)
                .open_subkey_with_flags(&app_path, access)
                .and_then(|key| key.get_value::<String, _>(""));
            if let Ok(path) = path {
                let path = PathBuf::from(path.trim().trim_matches('"'));
                if path.is_absolute() && path.is_file() {
                    return Some(path);
                }
            }
        }
        ["LOCALAPPDATA", "ProgramFiles", "ProgramFiles(x86)"]
            .into_iter()
            .filter_map(env::var_os)
            .map(|base| PathBuf::from(base).join(rel))
            .find(|path| path.is_file())
    }

    fn store_url(self) -> Option<String> {
        let (id, store) = match self {
            Self::Chrome => (
                option_env!("GUILIU_CHROME_EXTENSION_ID"),
                "https://chromewebstore.google.com/detail/",
            ),
            Self::Edge => (
                option_env!("GUILIU_EDGE_EXTENSION_ID"),
                "https://microsoftedge.microsoft.com/addons/detail/",
            ),
        };
        let id = id?;
        (id.len() == 32 && id.bytes().all(|letter| (b'a'..=b'p').contains(&letter)))
            .then(|| format!("{store}{id}"))
    }

    fn status(self) -> BrowserStatus {
        BrowserStatus {
            available: self.executable().is_some(),
            store: self.store_url().is_some(),
        }
    }
}

#[derive(Serialize)]
struct BrowserStatus {
    available: bool,
    store: bool,
}

#[derive(Serialize)]
pub struct SetupInfo {
    folder: Option<String>,
    chrome: BrowserStatus,
    edge: BrowserStatus,
}

#[tauri::command]
pub fn browser_extension_setup(app: AppHandle) -> SetupInfo {
    let folder = if cfg!(debug_assertions) {
        Some(PathBuf::from(env!("CARGO_MANIFEST_DIR")).with_file_name("extension"))
    } else {
        app.path()
            .resource_dir()
            .ok()
            .map(|dir| dir.join("browser-extension"))
    };
    SetupInfo {
        folder: folder
            .filter(|dir| dir.join("manifest.json").is_file())
            .map(|dir| dunce::simplified(&dir).to_string_lossy().into_owned()),
        chrome: Browser::Chrome.status(),
        edge: Browser::Edge.status(),
    }
}

#[tauri::command]
pub fn open_browser_extension_setup(browser: Browser) -> Result<(), String> {
    let executable = browser
        .executable()
        .ok_or_else(|| format!("未找到 {}", browser.name()))?;
    let page = browser.store_url().unwrap_or_else(|| match browser {
        Browser::Chrome => "chrome://extensions".to_owned(),
        Browser::Edge => "edge://extensions".to_owned(),
    });
    Command::new(executable)
        .arg(page)
        .spawn()
        .map(|_| ())
        .map_err(|err| format!("无法打开 {}。{err}", browser.name()))
}
