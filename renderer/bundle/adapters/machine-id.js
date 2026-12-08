// node-machine-id over the machine:id channel, which answers a keyed hash of
// the ID and never the ID. The channel is asynchronous and open to the main
// window only, so nothing is fetched until machineId() is called; the
// synchronous form answers what a call already fetched.
import { unavailable } from './unavailable.js'

let cached = null

export function machineId() {
  return window.IPCRenderer.invoke('machine:id').then((id) => (cached = String(id || '')))
}

export function machineIdSync() {
  if (cached === null) return unavailable('node-machine-id.machineIdSync')
  return cached
}

export default { machineId, machineIdSync }
