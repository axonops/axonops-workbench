Unicode true
ManifestDPIAware true
; Per-user, one-click style install, as electron-builder's NSIS default (package.json
; sets neither oneClick nor perMachine): no elevation, no directory page, nothing
; launched at the end, a licence page, desktop and Start menu shortcuts.
RequestExecutionLevel user

; Built by scripts/package-windows.sh:
;   makensis -DVERSION=<x.y.z> -DARCH=<amd64|arm64> -DSRC=<release dir> -DOUT=<installer.exe> installer.nsi
; The WebView2 runtime is installed with Microsoft's Evergreen bootstrapper,
; downloaded at install time when no runtime is present.
;
; The names below are the ones the Electron installer used, so that this one
; finds and replaces an Electron install and the Windows "Apps" list shows one entry:
;   APP_GUID     UUIDv5 of the appId com.axonops.workbench.cassandra, as electron-builder derives it
;   install dir  %LOCALAPPDATA%\Programs\axonops-workbench (package.json "name")
;   executable   "AxonOps Workbench.exe"; uninstaller "Uninstall AxonOps Workbench.exe"
; An existing install is removed by deleting its files, not by running its
; uninstaller: the Electron uninstaller asks "remove all application data?"
; (resources/uninstaller.nsh) even when run silently for an upgrade, and the
; data in %USERPROFILE%\axonops-workbench must survive an upgrade.

!ifndef VERSION
  !error "VERSION is not defined"
!endif
!ifndef ARCH
  !error "ARCH is not defined"
!endif
!ifndef SRC
  !error "SRC is not defined"
!endif
!ifndef OUT
  !error "OUT is not defined"
!endif

; SIGN_CMD, when given, is a command that signs the file passed as its argument.
; makensis runs it on the uninstaller it generates, so the uninstaller inside the
; installer is signed too (the installer itself is signed afterwards).
!ifdef SIGN_CMD
  !uninstfinalize '"${SIGN_CMD}" "%1"' = 0
!endif

!define PRODUCT "AxonOps Workbench"
!define COMPANY "AxonOps"
!define APP_ID "com.axonops.workbench.cassandra"
!define APP_GUID "1c274e24-2280-5acd-86a6-6f8a4f8ebd28"
!define EXE "${PRODUCT}.exe"
!define UNINSTALLER "Uninstall ${PRODUCT}.exe"
!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_GUID}"
!define INSTALL_KEY "Software\${APP_GUID}"
!define WEBVIEW2_CLIENT "Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

!include "MUI2.nsh"
!include "LogicLib.nsh"

Name "${PRODUCT}"
OutFile "${OUT}"
InstallDir "$LOCALAPPDATA\Programs\axonops-workbench"
InstallDirRegKey HKCU "${INSTALL_KEY}" "InstallLocation"
BrandingText "${PRODUCT} ${VERSION}"
SetCompressor /SOLID lzma

VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "${PRODUCT}"
VIAddVersionKey "CompanyName" "${COMPANY}"
VIAddVersionKey "FileDescription" "${PRODUCT} Installer (${ARCH})"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "(c) 2025 AxonOps Limited"

!define MUI_ICON "..\..\renderer\assets\images\axonops-icon-256x256.ico"
!define MUI_UNICON "..\..\renderer\assets\images\axonops-icon-256x256.ico"
!define MUI_ABORTWARNING

!insertmacro MUI_PAGE_LICENSE "..\..\LICENSE"
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Function .onInit
  SetShellVarContext current
FunctionEnd

Function un.onInit
  SetShellVarContext current
FunctionEnd

; Sets $0 to "1" when the runtime is installed, per machine or per user.
Function HasWebView2
  StrCpy $0 ""
  ReadRegStr $1 HKLM "SOFTWARE\WOW6432Node\${WEBVIEW2_CLIENT}" "pv"
  ${If} $1 == ""
    ReadRegStr $1 HKLM "SOFTWARE\${WEBVIEW2_CLIENT}" "pv"
  ${EndIf}
  ${If} $1 == ""
    ReadRegStr $1 HKCU "Software\${WEBVIEW2_CLIENT}" "pv"
  ${EndIf}
  ${If} $1 != ""
  ${AndIf} $1 != "0.0.0.0"
    StrCpy $0 "1"
  ${EndIf}
FunctionEnd

Section "Install"
  SetRegView 64
  SetAutoClose true

  ; Replace an earlier install (Electron or this installer): same key, same layout.
  ReadRegStr $2 HKCU "${INSTALL_KEY}" "InstallLocation"
  ${If} $2 != ""
  ${AndIf} ${FileExists} "$2\${UNINSTALLER}"
    retry_old:
    ClearErrors
    ${If} ${FileExists} "$2\${EXE}"
      Delete "$2\${EXE}"
    ${EndIf}
    ${If} ${Errors}
      MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "${PRODUCT} is running. Close it and retry." /SD IDCANCEL IDRETRY retry_old
      Abort
    ${EndIf}
    SetOutPath "$TEMP"
    RMDir /r "$2"
  ${EndIf}

  Call HasWebView2
  ${If} $0 == ""
    DetailPrint "Installing the WebView2 runtime"
    InitPluginsDir
    NSISdl::download "https://go.microsoft.com/fwlink/p/?LinkId=2124703" "$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe"
    Pop $1
    ${If} $1 != "success"
      MessageBox MB_OK|MB_ICONSTOP "The WebView2 runtime could not be downloaded ($1). Install it from https://developer.microsoft.com/microsoft-edge/webview2/ and run this installer again." /SD IDOK
      Abort
    ${EndIf}
    ExecWait '"$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe" /silent /install'
  ${EndIf}

  SetOutPath "$INSTDIR"
  File "/oname=${EXE}" "${SRC}\workbench.exe"
  SetOutPath "$INSTDIR\data"
  File "${SRC}\data\credits.db"
  SetOutPath "$INSTDIR"
  File "..\..\renderer\assets\images\axonops-icon-256x256.ico"
  File "${SRC}\LICENSE"
  File "${SRC}\NOTICE"
  File "${SRC}\THIRD-PARTY-NOTICES.txt"

  CreateShortCut "$SMPROGRAMS\${PRODUCT}.lnk" "$INSTDIR\${EXE}" "" "$INSTDIR\${EXE}" 0
  CreateShortCut "$DESKTOP\${PRODUCT}.lnk" "$INSTDIR\${EXE}" "" "$INSTDIR\${EXE}" 0

  WriteUninstaller "$INSTDIR\${UNINSTALLER}"
  WriteRegStr HKCU "${INSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${INSTALL_KEY}" "KeepShortcuts" "true"
  WriteRegStr HKCU "${INSTALL_KEY}" "ShortcutName" "${PRODUCT}"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayName" "${PRODUCT}"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINST_KEY}" "Publisher" "${COMPANY}"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\${EXE},0"
  WriteRegStr HKCU "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINST_KEY}" "UninstallString" '"$INSTDIR\${UNINSTALLER}" /currentuser'
  WriteRegStr HKCU "${UNINST_KEY}" "QuietUninstallString" '"$INSTDIR\${UNINSTALLER}" /currentuser /S'
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoRepair" 1
  ; Nothing is started when the installer ends (runAfterFinish is false in package.json).
SectionEnd

Section "Uninstall"
  SetRegView 64
  Delete "$SMPROGRAMS\${PRODUCT}.lnk"
  Delete "$DESKTOP\${PRODUCT}.lnk"
  SetOutPath "$TEMP"
  RMDir /r "$INSTDIR"
  DeleteRegKey HKCU "${UNINST_KEY}"
  DeleteRegKey HKCU "${INSTALL_KEY}"

  ; resources/uninstaller.nsh, with a default for silent runs: keep the data.
  MessageBox MB_YESNO "Do you want to remove all application data?" /SD IDNO IDNO SkipDataRemoval
    RMDir /r "$PROFILE\axonops-workbench"
  SkipDataRemoval:
SectionEnd
