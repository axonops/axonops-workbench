// keytar over the keytar:* channels. Which service names are allowed and how
// they map to keychain slots is decided in Go; a missing entry answers null.
const ipc = () => window.IPCRenderer

export const findPassword = (service) => ipc().invoke('keytar:find', { service, account: '' })
export const setPassword = (service, account, password) => ipc().invoke('keytar:set', { service, account, password })
export const deletePassword = (service, account) => ipc().invoke('keytar:delete', { service, account })

// The keychain service never lists or reads by account, on purpose: the
// calls are rejected, as keytar's would be on a failing backend.
export const findCredentials = (service) => Promise.reject(new Error('keytar.findCredentials is not available in the webview'))
export const getPassword = (service, account) => Promise.reject(new Error('keytar.getPassword is not available in the webview'))

export default { findPassword, setPassword, deletePassword, findCredentials, getPassword }
