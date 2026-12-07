// The constants of "os" the renderer reads. The platform and architecture are
// the Go build's (window.__goPlatform, set by the IPC shim); the file system
// locations are not known to a webview: they answer an empty text and are reported as unavailable.
import { note } from './unavailable.js'

const info = window.__goPlatform || { os: '', arch: '' }
const PLATFORMS = { linux: 'linux', darwin: 'darwin', windows: 'win32' }
const platformName = PLATFORMS[info.os] || info.os
const ARCHS = { amd64: 'x64', '386': 'ia32' }

export const EOL = platformName === 'win32' ? '\r\n' : '\n'
export const platform = () => platformName
export const arch = () => ARCHS[info.arch] || info.arch
export const type = () => (platformName === 'win32' ? 'Windows_NT' : platformName === 'darwin' ? 'Darwin' : 'Linux')
export const release = () => ''
export const homedir = () => (note('os.homedir'), '')
export const tmpdir = () => (note('os.tmpdir'), '')

export default { EOL, platform, arch, type, release, homedir, tmpdir }
