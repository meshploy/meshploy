; The Meshploy app's Windows installer, built by build/windows/package.sh:
;
;   makensis -DVERSION=0.30.0 -DVERSION4=0.30.0.0 -DSRC=<folder> -DOUTFILE=<setup.exe> installer.nsi
;
; It installs for the person running it, in %LOCALAPPDATA%\Programs\Meshploy,
; so it needs no administrator: joining this computer to a mesh asks for that
; itself, when it is done. Installing again over an older version upgrades it.

Unicode true
!include "MUI2.nsh"

!define APP "Meshploy"
!define EXE "meshploy-desktop.exe"
; The app's id everywhere: its single-instance name and its start-at-login
; entry (HKCU\...\Run), which Wails names after it.
!define APPID "com.meshploy.desktop"
!define UNINSTKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APPID}"
; WebView2, which draws the window. Windows 11 has it; Windows 10 has had it
; through Windows Update since 2021.
!define WEBVIEW2 "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
!define WEBVIEW2URL "https://go.microsoft.com/fwlink/p/?LinkId=2124703"

Name "${APP}"
OutFile "${OUTFILE}"
InstallDir "$LOCALAPPDATA\Programs\${APP}"
RequestExecutionLevel user
SetCompressor /SOLID lzma
BrandingText "${APP} ${VERSION}"

VIProductVersion "${VERSION4}"
VIFileVersion "${VERSION4}"
VIAddVersionKey "ProductName" "${APP}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "FileDescription" "${APP} installer"
VIAddVersionKey "CompanyName" "Meshploy"
VIAddVersionKey "LegalCopyright" "Meshploy"

!define MUI_ICON "icon.ico"
!define MUI_UNICON "icon.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\${EXE}"
!define MUI_FINISHPAGE_RUN_TEXT "Open ${APP}"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

; A version of 0.0.0.0 is how an uninstalled one is left behind.
Function KnownWebView2
  StrCmp $0 "0.0.0.0" 0 +2
  StrCpy $0 ""
FunctionEnd

; WebView2's version in $0, empty when this computer does not have it.
Function FindWebView2
  ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\${WEBVIEW2}" "pv"
  Call KnownWebView2
  StrCmp $0 "" 0 done
  ReadRegStr $0 HKLM "SOFTWARE\Microsoft\EdgeUpdate\Clients\${WEBVIEW2}" "pv"
  Call KnownWebView2
  StrCmp $0 "" 0 done
  ReadRegStr $0 HKCU "Software\Microsoft\EdgeUpdate\Clients\${WEBVIEW2}" "pv"
  Call KnownWebView2
done:
FunctionEnd

; Microsoft's own small installer for it, which installs it for this person
; when nobody gives it administrator rights.
Function GetWebView2
  Call FindWebView2
  StrCmp $0 "" 0 have
  DetailPrint "Installing Microsoft Edge WebView2, which draws the window. This can take a few minutes..."
  InitPluginsDir
  nsExec::Exec '"$SYSDIR\curl.exe" -fsSL --proto-redir =https -o "$PLUGINSDIR\webview2.exe" "${WEBVIEW2URL}"'
  Pop $1
  StrCmp $1 "0" 0 missing
  ExecWait '"$PLUGINSDIR\webview2.exe" /silent /install'
  Call FindWebView2
  StrCmp $0 "" 0 have
missing:
  MessageBox MB_YESNO|MB_ICONEXCLAMATION "${APP} needs Microsoft Edge WebView2, which could not be installed.$\r$\n$\r$\nDownload it from Microsoft? Install it, then run this installer again." /SD IDNO IDNO +2
  ExecShell "open" "${WEBVIEW2URL}"
  SetErrorLevel 2
  Abort "Microsoft Edge WebView2 is missing."
have:
FunctionEnd

Section "Install"
  Call GetWebView2

  ; A running app holds its file: it is closed first, and started again from
  ; the last page.
  nsExec::Exec 'taskkill /F /IM "${EXE}"'
  Sleep 500

  SetOutPath "$INSTDIR"
  File "${SRC}\${EXE}"
  File "${SRC}\LICENSE.txt"
  File "${SRC}\TRADEMARK.md"
  File "${SRC}\THIRD-PARTY-NOTICES.md"
  File "icon.ico"
  WriteUninstaller "$INSTDIR\uninstall.exe"

  CreateShortcut "$SMPROGRAMS\${APP}.lnk" "$INSTDIR\${EXE}" "" "$INSTDIR\icon.ico"

  WriteRegStr HKCU "${UNINSTKEY}" "DisplayName" "${APP}"
  WriteRegStr HKCU "${UNINSTKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTKEY}" "Publisher" "Meshploy"
  WriteRegStr HKCU "${UNINSTKEY}" "URLInfoAbout" "https://meshploy.com"
  WriteRegStr HKCU "${UNINSTKEY}" "DisplayIcon" "$INSTDIR\icon.ico"
  WriteRegStr HKCU "${UNINSTKEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTKEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTKEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTKEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTKEY}" "NoRepair" 1
SectionEnd

; The spaces signed in to stay in the person's settings folder, so installing
; again finds them. Leaving the mesh is the mesh client's own uninstall.
Section "Uninstall"
  nsExec::Exec 'taskkill /F /IM "${EXE}"'
  Sleep 500

  ; Starting at login goes with the app. Where it was on, the app is left to set
  ; it again if it is installed again; where the person turned it off, it stays off.
  ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "${APPID}"
  StrCmp $0 "" +2
  Delete "$APPDATA\Meshploy\autostart-chosen"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "${APPID}"
  Delete "$SMPROGRAMS\${APP}.lnk"
  Delete "$INSTDIR\${EXE}"
  Delete "$INSTDIR\LICENSE.txt"
  Delete "$INSTDIR\TRADEMARK.md"
  Delete "$INSTDIR\THIRD-PARTY-NOTICES.md"
  Delete "$INSTDIR\icon.ico"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"
  DeleteRegKey HKCU "${UNINSTKEY}"
SectionEnd
