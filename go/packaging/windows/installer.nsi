Unicode true
ManifestDPIAware true
RequestExecutionLevel admin

; Built by scripts/package-windows.sh:
;   makensis -DVERSION=<x.y.z> -DARCH=<amd64|arm64> -DSRC=<release dir> -DOUT=<installer.exe> installer.nsi
; The WebView2 runtime is installed with Microsoft's Evergreen bootstrapper,
; downloaded at install time when no runtime is present.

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

!define PRODUCT "AxonOps Workbench"
!define COMPANY "AxonOps"
!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\AxonOpsWorkbench"
!define WEBVIEW2_KEY "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

!include "MUI2.nsh"
!include "LogicLib.nsh"

Name "${PRODUCT}"
OutFile "${OUT}"
InstallDir "$PROGRAMFILES64\${COMPANY}\${PRODUCT}"
InstallDirRegKey HKLM "${UNINST_KEY}" "InstallLocation"
BrandingText "${PRODUCT} ${VERSION}"

VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "${PRODUCT}"
VIAddVersionKey "CompanyName" "AxonOps Limited"
VIAddVersionKey "FileDescription" "${PRODUCT} Installer (${ARCH})"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "(c) 2025 AxonOps Limited"

!define MUI_ICON "..\..\..\renderer\assets\images\axonops-icon-256x256.ico"
!define MUI_UNICON "..\..\..\renderer\assets\images\axonops-icon-256x256.ico"
!define MUI_ABORTWARNING

!insertmacro MUI_PAGE_LICENSE "..\..\..\LICENSE"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Section "Install"
  SetRegView 64

  ReadRegStr $0 HKLM "${WEBVIEW2_KEY}" "pv"
  ${If} $0 == ""
  ${OrIf} $0 == "0.0.0.0"
    DetailPrint "Installing the WebView2 runtime"
    InitPluginsDir
    NSISdl::download "https://go.microsoft.com/fwlink/p/?LinkId=2124703" "$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe"
    Pop $1
    ${If} $1 != "success"
      MessageBox MB_OK|MB_ICONSTOP "The WebView2 runtime could not be downloaded ($1). Install it from https://developer.microsoft.com/microsoft-edge/webview2/ and run this installer again."
      Abort
    ${EndIf}
    ExecWait '"$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe" /silent /install'
  ${EndIf}

  SetOutPath "$INSTDIR"
  File "${SRC}\workbench.exe"
  SetOutPath "$INSTDIR\data"
  File "${SRC}\data\credits.db"
  SetOutPath "$INSTDIR"
  File "..\..\..\renderer\assets\images\axonops-icon-256x256.ico"

  CreateShortCut "$SMPROGRAMS\${PRODUCT}.lnk" "$INSTDIR\workbench.exe" "" "$INSTDIR\axonops-icon-256x256.ico"
  CreateShortCut "$DESKTOP\${PRODUCT}.lnk" "$INSTDIR\workbench.exe" "" "$INSTDIR\axonops-icon-256x256.ico"

  WriteUninstaller "$INSTDIR\uninstall.exe"
  WriteRegStr HKLM "${UNINST_KEY}" "DisplayName" "${PRODUCT}"
  WriteRegStr HKLM "${UNINST_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${UNINST_KEY}" "Publisher" "AxonOps Limited"
  WriteRegStr HKLM "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\axonops-icon-256x256.ico"
  WriteRegStr HKLM "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKLM "${UNINST_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegDWORD HKLM "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKLM "${UNINST_KEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  SetRegView 64
  Delete "$SMPROGRAMS\${PRODUCT}.lnk"
  Delete "$DESKTOP\${PRODUCT}.lnk"
  RMDir /r "$INSTDIR"
  DeleteRegKey HKLM "${UNINST_KEY}"

  IfSilent SkipDataRemoval
  MessageBox MB_YESNO "Do you want to remove all application data?" IDNO SkipDataRemoval
    RMDir /r "$PROFILE\axonops-workbench"
  SkipDataRemoval:
SectionEnd
