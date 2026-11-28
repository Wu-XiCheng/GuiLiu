use std::io::{self, ErrorKind};

use winreg::enums::{HKEY_CURRENT_USER, KEY_QUERY_VALUE};
use winreg::RegKey;

const RUN_KEY: &str = r"Software\Microsoft\Windows\CurrentVersion\Run";
const APP_NAME: &str = "GuiLiu";
pub const TRAY_ARG: &str = "--start-in-tray";

pub fn enabled() -> io::Result<bool> {
    let user = RegKey::predef(HKEY_CURRENT_USER);
    match user
        .open_subkey_with_flags(RUN_KEY, KEY_QUERY_VALUE)
        .and_then(|key| key.get_value::<String, _>(APP_NAME))
    {
        Ok(_) => Ok(true),
        Err(err) if err.kind() == ErrorKind::NotFound => Ok(false),
        Err(err) => Err(err),
    }
}

pub fn set_enabled(enabled: bool) -> io::Result<()> {
    let user = RegKey::predef(HKEY_CURRENT_USER);
    let (key, _) = user.create_subkey(RUN_KEY)?;
    if enabled {
        let exe = std::env::current_exe()?;
        let command = format!("\"{}\" {TRAY_ARG}", exe.display());
        key.set_value(APP_NAME, &command)
    } else {
        match key.delete_value(APP_NAME) {
            Err(err) if err.kind() == ErrorKind::NotFound => Ok(()),
            result => result,
        }
    }
}
