Unicode true
!include "MUI2.nsh"
Name "纸鸢"
OutFile "..\dist\Kitestring-${VERSION}-win-x64-Setup.exe"
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\KitestringPersonal"
SetCompressor /SOLID lzma
SetCompressorDictSize 32
Icon "kite.ico"
UninstallIcon "kite.ico"
VIProductVersion "${VERSION}.0"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductName" "纸鸢"
VIAddVersionKey "FileDescription" "纸鸢桌面版安装程序"
VIAddVersionKey "LegalCopyright" "Kitestring contributors"
!define MUI_ICON "kite.ico"
!define MUI_WELCOMEFINISHPAGE_BITMAP "welcome.bmp"
!define MUI_UNICON "kite.ico"
!define MUI_WELCOMEPAGE_TITLE "安装纸鸢"
!define MUI_WELCOMEPAGE_TEXT "纸鸢将安装到当前用户的应用目录。$\r$\n$\r$\n首次打开时，请填写工作区地址。升级会保留已连接的站点和本地草稿。"
!define MUI_FINISHPAGE_RUN "$INSTDIR\app\Kitestring.exe"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\KitestringPersonal"

Section
  SetShellVarContext current
  SetOutPath "$INSTDIR\app"
  File /r "..\.local\windows\application\*.*"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\纸鸢.lnk" "$INSTDIR\app\Kitestring.exe"
  WriteRegStr HKCU "${UNKEY}" "DisplayName" "纸鸢"
  WriteRegStr HKCU "${UNKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNKEY}" "DisplayIcon" "$INSTDIR\app\Kitestring.exe"
  WriteRegStr HKCU "${UNKEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${UNKEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNKEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  SetShellVarContext current
  Delete "$SMPROGRAMS\纸鸢.lnk"
  DeleteRegKey HKCU "${UNKEY}"
  IfFileExists "$INSTDIR\app\Kitestring.exe" 0 +2
  RMDir /r "$INSTDIR\app"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
SectionEnd
