// node-rsa has no counterpart in the webview: secrets are sealed and opened
// by the main process (the crypto service in Go), so the page never holds a
// key. The public key is a fixed sentinel that the renderer's sealSecret
// recognises and leaves the text alone for; every real RSA operation is
// reported as unavailable.
import { unavailable } from './unavailable.js'

export const MAIN_PROCESS_KEY = 'main-process'

export default class NodeRSA {
  constructor(key, format) {
    this.format = format
  }

  exportKey(format) {
    if (format === 'public' || format === undefined) return MAIN_PROCESS_KEY
    return unavailable('node-rsa.exportKey')
  }

  encrypt() { return unavailable('node-rsa.encrypt') }
  decrypt() { return unavailable('node-rsa.decrypt') }
  sign() { return unavailable('node-rsa.sign') }
  verify() { return unavailable('node-rsa.verify') }
  generateKeyPair() { return unavailable('node-rsa.generateKeyPair') }
}

NodeRSA.MAIN_PROCESS_KEY = MAIN_PROCESS_KEY
