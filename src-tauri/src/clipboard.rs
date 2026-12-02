//! Clipboard watch for the "new task from clipboard" flow.
//!
//! We poll `GetClipboardSequenceNumber`, which is a single user32 call and does
//! not open the clipboard. Only when the sequence number changes do we read the
//! text and forward standalone download URLs to the frontend.

use std::ffi::c_void;
use std::io;
use std::sync::RwLock;
use std::thread;
use std::time::{Duration, Instant};

use tauri::{AppHandle, Emitter, Url};

const DEFAULT_SUFFIXES: &str = include_str!("../../src/clipboard-suffixes.txt");

struct WatchSettings {
    enabled: bool,
    suffixes: Vec<String>,
    ignore_sequence: u32,
}

static WATCH: RwLock<WatchSettings> = RwLock::new(WatchSettings {
    enabled: false,
    suffixes: Vec::new(),
    ignore_sequence: 0,
});

const CF_UNICODETEXT: u32 = 13;
const GMEM_MOVEABLE: u32 = 0x0002;
const MAX_TEXT_UNITS: usize = 128 * 1024;
const POLL_INTERVAL: Duration = Duration::from_millis(250);
const REPEAT_INTERVAL: Duration = Duration::from_secs(2);

#[link(name = "user32")]
extern "system" {
    fn GetClipboardSequenceNumber() -> u32;
    fn OpenClipboard(owner: *mut c_void) -> i32;
    fn CloseClipboard() -> i32;
    fn EmptyClipboard() -> i32;
    fn GetClipboardData(format: u32) -> *mut c_void;
    fn SetClipboardData(format: u32, handle: *mut c_void) -> *mut c_void;
}

#[link(name = "kernel32")]
extern "system" {
    fn GlobalAlloc(flags: u32, bytes: usize) -> *mut c_void;
    fn GlobalFree(mem: *mut c_void) -> *mut c_void;
    fn GlobalLock(mem: *mut c_void) -> *mut c_void;
    fn GlobalUnlock(mem: *mut c_void) -> i32;
    fn GlobalSize(mem: *mut c_void) -> usize;
}

pub fn configure(enabled: bool, suffixes: Option<Vec<String>>) -> Result<(), String> {
    let suffixes = suffixes.unwrap_or_else(|| {
        DEFAULT_SUFFIXES
            .split_ascii_whitespace()
            .map(str::to_owned)
            .collect()
    });
    if suffixes.len() > 128 || suffixes.iter().any(|suffix| !valid_suffix(suffix)) {
        return Err("文件后缀格式无效".into());
    }
    let mut settings = WATCH.write().unwrap_or_else(|err| err.into_inner());
    *settings = WatchSettings {
        enabled,
        suffixes,
        ignore_sequence: clipboard_seq(),
    };
    Ok(())
}

pub fn write_text(owner: *mut c_void, text: &str) -> io::Result<()> {
    let data: Vec<_> = text.encode_utf16().chain(Some(0)).collect();
    if data.len() > MAX_TEXT_UNITS || text.contains('\0') {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            "无效的剪贴板文本",
        ));
    }
    let mut settings = WATCH.write().unwrap_or_else(|err| err.into_inner());
    unsafe {
        let handle = GlobalAlloc(GMEM_MOVEABLE, std::mem::size_of_val(data.as_slice()));
        if handle.is_null() {
            return Err(io::Error::last_os_error());
        }
        let buffer = GlobalLock(handle).cast::<u16>();
        if buffer.is_null() {
            let error = io::Error::last_os_error();
            GlobalFree(handle);
            return Err(error);
        }
        buffer.copy_from_nonoverlapping(data.as_ptr(), data.len());
        GlobalUnlock(handle);
        if OpenClipboard(owner) == 0 {
            let error = io::Error::last_os_error();
            GlobalFree(handle);
            return Err(error);
        }
        let result = if EmptyClipboard() == 0 || SetClipboardData(CF_UNICODETEXT, handle).is_null()
        {
            let error = io::Error::last_os_error();
            GlobalFree(handle);
            Err(error)
        } else {
            // Clipboard ownership has transferred to Windows. Ignore this app's own copy.
            settings.ignore_sequence = clipboard_seq();
            Ok(())
        };
        CloseClipboard();
        result
    }
}

fn valid_suffix(suffix: &str) -> bool {
    suffix.len() <= 32
        && suffix.split('.').all(|part| {
            let mut bytes = part.bytes();
            bytes
                .next()
                .is_some_and(|byte| byte.is_ascii_digit() || byte.is_ascii_lowercase())
                && bytes.all(|byte| {
                    byte.is_ascii_digit()
                        || byte.is_ascii_lowercase()
                        || matches!(byte, b'+' | b'-')
                })
        })
}

pub fn spawn(app: AppHandle) {
    thread::spawn(move || {
        let mut seen_seq = clipboard_seq();
        let mut last_capture = None;
        loop {
            thread::sleep(POLL_INTERVAL);
            let seq = clipboard_seq();
            if seq == seen_seq {
                continue;
            }
            {
                let settings = WATCH.read().unwrap_or_else(|err| err.into_inner());
                if !settings.enabled || seq == settings.ignore_sequence {
                    seen_seq = seq;
                    continue;
                }
            }
            let Ok(text) = read_clipboard_text() else {
                continue;
            };
            seen_seq = seq;
            let links = {
                let settings = WATCH.read().unwrap_or_else(|err| err.into_inner());
                if !settings.enabled || seq == settings.ignore_sequence || seq != clipboard_seq() {
                    continue;
                }
                text.as_deref()
                    .and_then(|text| capture_links(text, &settings.suffixes))
            };
            let Some(links) = links else {
                continue;
            };
            let now = Instant::now();
            if last_capture.as_ref().is_some_and(|(last, sent)| {
                last == &links && now.duration_since(*sent) < REPEAT_INTERVAL
            }) {
                continue;
            }
            if app.emit("clipboard-link", &links).is_ok() {
                last_capture = Some((links, now));
            }
        }
    });
}

fn clipboard_seq() -> u32 {
    unsafe { GetClipboardSequenceNumber() }
}

fn capture_links(text: &str, suffixes: &[String]) -> Option<String> {
    let mut links = Vec::new();
    for line in text.lines().map(str::trim).filter(|line| !line.is_empty()) {
        // A note or webpage selection can contain a link on its own line.
        // Only a clipboard containing a list of download links opens a task.
        let link = download_link(line, suffixes)?;
        if links.len() < 32 && !links.contains(&link) {
            links.push(link);
        }
    }
    (!links.is_empty()).then(|| links.join("\n"))
}

pub fn read_clipboard_text() -> io::Result<Option<String>> {
    unsafe {
        if OpenClipboard(std::ptr::null_mut()) == 0 {
            // Another process holds the clipboard; the next tick will retry.
            return Err(io::Error::last_os_error());
        }
        let handle = GetClipboardData(CF_UNICODETEXT);
        if handle.is_null() {
            CloseClipboard();
            return Ok(None);
        }
        let units = GlobalSize(handle) / std::mem::size_of::<u16>();
        if units == 0 || units > MAX_TEXT_UNITS {
            CloseClipboard();
            return Ok(None);
        }
        let ptr = GlobalLock(handle) as *const u16;
        if ptr.is_null() {
            CloseClipboard();
            return Ok(None);
        }
        let mut len = 0usize;
        while len < units {
            if *ptr.add(len) == 0 {
                break;
            }
            len += 1;
        }
        let slice = std::slice::from_raw_parts(ptr, len);
        let text = String::from_utf16_lossy(slice);
        GlobalUnlock(handle);
        CloseClipboard();
        Ok(Some(text))
    }
}

fn download_link<'a>(raw: &'a str, suffixes: &[String]) -> Option<&'a str> {
    let text = raw.trim();
    if text.len() > 8192 || text.chars().any(|c| c.is_whitespace() || c.is_control()) {
        return None;
    }
    let url = Url::parse(text).ok()?;
    if text.starts_with("magnet:?") {
        let has_topic = url.query_pairs().any(|(key, value)| {
            key == "xt" && (value.starts_with("urn:btih:") || value.starts_with("urn:btmh:"))
        });
        return has_topic.then_some(text);
    }
    let (_, authority) = text.split_once("://")?;
    let ftp = matches!(url.scheme(), "ftp" | "ftps");
    if !matches!(url.scheme(), "http" | "https" | "ftp" | "ftps")
        || authority.starts_with(['/', '\\'])
        || (ftp && (url.query().is_some() || url.fragment().is_some()))
        || !url.username().is_empty()
        || url.password().is_some()
    {
        return None;
    }
    let host = url.host_str()?.trim_end_matches('.');
    let mut path = url.path_segments()?;
    let name = path.next_back()?.to_ascii_lowercase().replace("%2e", ".");
    if !suffixes.iter().any(|suffix| {
        name.strip_suffix(suffix.as_str())
            .is_some_and(|stem| stem.len() > 1 && stem.ends_with('.'))
    }) {
        return None;
    }
    // GitHub file viewers, repository names and release tags can end in a
    // file extension too. Its download routes put the actual filename last.
    if !ftp && matches!(host, "github.com" | "www.github.com") {
        match path.nth(2) {
            Some("archive" | "raw") => {}
            Some("releases") if path.next() == Some("download") => {}
            _ => return None,
        }
    }
    Some(text)
}

#[cfg(test)]
mod tests {
    use super::{capture_links, download_link, valid_suffix, DEFAULT_SUFFIXES};

    fn defaults() -> Vec<String> {
        DEFAULT_SUFFIXES
            .split_ascii_whitespace()
            .map(str::to_owned)
            .collect()
    }

    #[test]
    fn accepts_file_links() {
        let suffixes = defaults();
        for raw in [
            "https://example.com/files/a.zip",
            "  http://127.0.0.1:8899/big.bin  ",
            "HTTPS://example.com/a.TAR.GZ?token=123#download",
            "https://example.com/files/book%2EPDF",
            "ftp://example.com/a.zip",
            "ftps://example.com/files/book.pdf",
            "https://github.com/team/tool/releases/download/v1/a.zip",
            "https://github.com/team/tool/archive/refs/tags/v1.zip",
            "magnet:?xt=urn%3Abtih%3A0123456789012345678901234567890123456789",
        ] {
            assert!(download_link(raw, &suffixes).is_some(), "missed {raw}");
        }
    }

    #[test]
    fn rejects_non_downloads() {
        let suffixes = defaults();
        for raw in [
            "https://example.com",
            "https://example.com/docs/article",
            "https://example.com/index.html",
            "https://example.com/?download=1",
            "https://example.com/view?filename=book.zip",
            "https://example.com/view#book.zip",
            "https://example.com/files.zip/",
            "https://example.com/readme.md",
            "https://github.com/team/tool/releases/tag/v1.zip",
            "https://github.com/team/tool/blob/main/book.pdf?raw=true",
            "https://secure:password@example.com/download.zip",
            "hello world https://example.com/a.zip",
            "ftp://user:password@example.com/a.zip",
            "ftps://example.com/a.zip?file=1",
            "https:///a.zip",
            "magnet:?dn=example",
            "",
        ] {
            assert!(download_link(raw, &suffixes).is_none(), "captured {raw}");
        }
    }

    #[test]
    fn captures_distinct_links_in_order() {
        let text =
            "\r\n https://example.com/a.zip \nhttps://example.com/a.zip\nhttps://example.com/b.zip";
        assert_eq!(
            capture_links(text, &defaults()).as_deref(),
            Some("https://example.com/a.zip\nhttps://example.com/b.zip")
        );
    }

    #[test]
    fn ignores_notes_and_mixed_page_links() {
        let suffixes = defaults();
        assert!(capture_links("下载地址\nhttps://example.com/a.zip", &suffixes).is_none());
        assert!(capture_links(
            "https://example.com/a.zip\nhttps://example.com/article",
            &suffixes
        )
        .is_none());
    }

    #[test]
    fn custom_whitelist_replaces_defaults_and_accepts_compound_suffixes() {
        let suffixes = vec!["tar.gz".to_owned(), "whl".to_owned()];
        assert!(suffixes.iter().all(|suffix| valid_suffix(suffix)));
        assert!(defaults().iter().all(|suffix| valid_suffix(suffix)));
        assert!(download_link("https://example.com/archive.TAR.GZ?token=123", &suffixes).is_some());
        assert!(download_link("https://example.com/package.whl", &suffixes).is_some());
        assert!(download_link("https://example.com/fake-tar.gz", &suffixes).is_none());
        assert!(download_link("https://example.com/old.zip", &suffixes).is_none());
        assert!(download_link("https://example.com/archive.tar.gz", &[]).is_none());
        assert!(download_link(
            "magnet:?xt=urn:btih:0123456789012345678901234567890123456789",
            &[]
        )
        .is_some());
        assert!(!valid_suffix("*"));
        assert!(!valid_suffix("tar..gz"));
    }
}
