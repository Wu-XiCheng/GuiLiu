!macro NSIS_HOOK_POSTINSTALL
  ${IfNot} ${Silent}
  ${AndIf} $PassiveMode <> 1
  ${AndIf} $UpdateMode <> 1
    MessageBox MB_YESNO|MB_ICONQUESTION "归流扩展文件已随安装包放好。要现在打开 Chrome 或 Edge 的扩展安装指引吗？" /SD IDNO IDNO guiliu_skip_browser_setup
    nsis_tauri_utils::RunAsUser "$INSTDIR\${MAINBINARYNAME}.exe" "--browser-extension-setup"
    guiliu_skip_browser_setup:
  ${EndIf}
!macroend
