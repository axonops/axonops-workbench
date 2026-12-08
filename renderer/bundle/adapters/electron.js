// The bundles' "electron": the renderer's ipcRenderer is the Wails IPC shim
// (shim/ipc-shim.js), which the page loads before the bundle.
import { unavailable } from './unavailable.js'

export const ipcRenderer = window.IPCRenderer

// Electron gave the path of a dropped File here; a webview never does.
export const webUtils = {
  getPathForFile: () => unavailable('electron.webUtils.getPathForFile')
}
