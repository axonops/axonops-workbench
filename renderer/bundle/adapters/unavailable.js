// An API the webview cannot provide. The use is recorded where the smoke
// probe reads it (only a probe build has window.__ipcDiag); unavailable() then
// fails the way the Node call would, so nothing is lost silently.
export function note(api) {
  const diag = window.__ipcDiag
  if (diag && Array.isArray(diag.unavailableApis) && diag.unavailableApis.length < 200 && !diag.unavailableApis.includes(api)) {
    diag.unavailableApis.push(api)
  }
}

export function unavailable(api) {
  note(api)
  throw new Error(`${api} is not available in the webview`)
}
