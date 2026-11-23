//! Clipboard watch for the "new task from clipboard" flow.
//!
//! We poll `GetClipboardSequenceNumber`, which is a single user32 call and does
//! not open the clipboard. Only when the sequence number changes do we read the
//! text, and only when it is an http(s) link do we tell the frontend. That keeps
//! the cost near zero and avoids holding the clipboard open (other apps would
//! see a busy clipboard).

use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread;
use std::time::Duration;

use tauri::{AppHandle, Emitter};

static ENABLED: AtomicBool = AtomicBool::new(true);

const CF_UNICODETEXT: u32 = 13;

#[link(name = "user32")]
extern "system" {
    fn GetClipboardSequenceNumber() -> u32;
    fn OpenClipboard(owner: *mut c_void) -> i32;
    fn CloseClipboard() -> i32;
    fn GetClipboardData(format: u32) -> *mut c_void;
}

#[link(name = "kernel32")]
extern "system" {
    fn GlobalLock(mem: *mut c_void) -> *mut c_void;
    fn GlobalUnlock(mem: *mut c_void) -> i32;
    fn GlobalSize(mem: *mut c_void) -> usize;
}

/// Turn the watch on or off. The poller keeps running either way so that
/// re-enabling it never replays whatever happened to be on the clipboard.
pub fn set_enabled(on: bool) {
    ENABLED.store(on, Ordering::Relaxed);
}

pub fn spawn(app: AppHandle) {
    thread::spawn(move || {
        let mut seen_seq = clipboard_seq();
        let mut last_link = String::new();
        loop {
            thread::sleep(Duration::from_millis(600));
            let seq = clipboard_seq();
            if seq == seen_seq {
                continue;
            }
            seen_seq = seq;
            if !ENABLED.load(Ordering::Relaxed) {
                continue;
            }
            let Some(link) = read_clipboard_link() else {
                continue;
            };
            // A copy of the same link twice should not open the dialog twice.
            if link == last_link {
                continue;
            }
            last_link = link.clone();
            let _ = app.emit("clipboard-link", link);
        }
    });
}

fn clipboard_seq() -> u32 {
    unsafe { GetClipboardSequenceNumber() }
}

/// Reads CF_UNICODETEXT and returns the first non-empty line if it looks like a
/// downloadable http(s) link.
fn read_clipboard_link() -> Option<String> {
    let text = read_clipboard_text()?;
    let first = text.lines().map(str::trim).find(|line| !line.is_empty())?;
    normalize_link(first)
}

fn read_clipboard_text() -> Option<String> {
    unsafe {
        if OpenClipboard(std::ptr::null_mut()) == 0 {
            // Another process holds the clipboard; the next tick will retry.
            return None;
        }
        let handle = GetClipboardData(CF_UNICODETEXT);
        if handle.is_null() {
            CloseClipboard();
            return None;
        }
        let ptr = GlobalLock(handle) as *const u16;
        if ptr.is_null() {
            CloseClipboard();
            return None;
        }
        let bytes = GlobalSize(handle);
        let units = bytes / std::mem::size_of::<u16>();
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
        Some(text)
    }
}

/// Keeps obviously non-download text (a sentence, a search query) out of the
/// popup. Anything starting with http(s) and free of whitespace qualifies.
pub fn normalize_link(raw: &str) -> Option<String> {
    let text = raw.trim();
    if text.len() < 12 || text.len() > 4096 {
        return None;
    }
    let lower = text.to_ascii_lowercase();
    if !(lower.starts_with("http://") || lower.starts_with("https://")) {
        return None;
    }
    if text.chars().any(|c| c.is_whitespace()) {
        return None;
    }
    // A bare scheme and host with no path is almost always a site the user is
    // browsing, not a file to fetch.
    match text.split_once("://") {
        Some((_, rest)) => {
            let path_start = rest.find('/').unwrap_or(rest.len());
            if path_start >= rest.len() || rest.len() - path_start < 2 {
                return None;
            }
        }
        None => return None,
    }
    Some(text.to_string())
}

#[cfg(test)]
mod tests {
    use super::normalize_link;

    #[test]
    fn accepts_file_links() {
        assert!(normalize_link("https://example.com/files/a.zip").is_some());
        assert!(normalize_link("  http://127.0.0.1:8899/big.bin  ").is_some());
    }

    #[test]
    fn rejects_non_downloads() {
        assert!(normalize_link("https://example.com").is_none());
        assert!(normalize_link("https://example.com/").is_none());
        assert!(normalize_link("hello world https://example.com/a.zip").is_none());
        assert!(normalize_link("ftp://example.com/a.zip").is_none());
        assert!(normalize_link("").is_none());
    }
}
