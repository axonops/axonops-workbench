// What the page's own scripts expect of Node and of the loader, for a page
// that runs from a bundle: process, global, Buffer, __dirname, a require that
// answers from the bundle's registry, and the script loader that evaluates the
// scripts registered at build time in the global scope, where a script tag
// would have put them. Imported first by the page's entry; the Electron build
// and the pages without a bundle never see it.
import path from 'path'
import { Buffer } from 'buffer'
import { asset, bundleRequire, hasModule, listing, scriptText } from './globals.js'

const diag = window.__ipcDiag || {}
for (const list of ['unresolvedModules', 'unavailableApis', 'moduleErrors']) diag[list] = diag[list] || []
diag.modulesLoaded = 0
// The facts the smoke probe reports about how the page was loaded.
diag.nodeCompat = false

function note(list, value) {
  if (list.indexOf(value) < 0 && list.length < 200) list.push(value)
}

const info = window.__goPlatform || { os: '', arch: '' }
const PLATFORMS = { linux: 'linux', darwin: 'darwin', windows: 'win32' }
const ARCHS = { amd64: 'x64', '386': 'ia32' }

window.global = window
window.process = window.process || {
  platform: PLATFORMS[info.os] || info.os,
  arch: ARCHS[info.arch] || info.arch,
  env: info.env || {},
  versions: {},
  argv: [],
  cwd: () => '/',
  nextTick(fn, ...args) { Promise.resolve().then(() => fn(...args)) }
}

// The scripts see __dirname as the folder of the page, as they do in Electron
// with node integration.
window.__dirname = path.dirname(location.pathname)
window.__filename = location.pathname

Object.defineProperty(window, 'Buffer', { configurable: true, writable: true, value: Buffer })

export function nodeRequire(request) {
  let name = String(request)
  if (name.slice(0, 5) === 'node:') name = name.slice(5)
  if (!hasModule(name)) {
    note(diag.unresolvedModules, `${name} (from ${location.pathname})`)
    const e = new Error(`Cannot find module '${name}'`)
    e.code = 'MODULE_NOT_FOUND'
    throw e
  }
  try {
    const exported = bundleRequire(name)
    diag.modulesLoaded++
    return exported
  } catch (err) {
    note(diag.moduleErrors, `${name}: ${String((err && err.message) || err).slice(0, 120)}`)
    throw err
  }
}
window.nodeRequire = nodeRequire

// The folder listings and the language files embedded at build time, for the
// code that would otherwise read them from disk. A page without a bundle has
// no __goAssets, and that code keeps to the file system.
Object.defineProperty(window, '__goAssets', {
  value: Object.freeze({
    list(folder) {
      const names = listing(folder)
      return names ? names.slice() : undefined
    },
    json(file) {
      const value = asset(file)
      return value === undefined ? undefined : JSON.parse(JSON.stringify(value))
    }
  })
})

// Monaco's AMD loader assigns its own function to window.require. Both have
// to keep working: AMD calls pass an array of module ids, Node calls a string.
// The assignment is caught and the two are told apart by their first argument.
let amdRequire = null
const dispatcher = function (first) {
  if (typeof first === 'string') return nodeRequire(first)
  return amdRequire.apply(this, arguments)
}
dispatcher.resolve = (request) => String(request)
Object.defineProperty(window, 'require', {
  configurable: true,
  get() {
    // AMD's own members (config, getConfig, ...) stay reachable.
    if (amdRequire) Object.keys(amdRequire).forEach((k) => { dispatcher[k] = amdRequire[k] })
    return dispatcher
  },
  set(v) { amdRequire = v }
})

// Evaluates a script in the global scope, the way a script tag does: its
// top-level declarations are the page's globals, shared with every other
// script. An inline script element runs when it is inserted, so the caller
// continues once the script has run.
// The page's policy lets inline scripts run only with the nonce of the
// response that served the page, which the server puts in a meta tag.
const nonceMeta = document.querySelector('meta[name="csp-nonce"]')
const nonce = (nonceMeta && nonceMeta.content) || ''

export function runGlobal(text, file) {
  const el = document.createElement('script')
  if (nonce) el.nonce = nonce
  el.textContent = `${text}\n//# sourceURL=${file}`
  document.head.appendChild(el)
  el.remove()
}

export function runRegistered(file) {
  const text = scriptText(file)
  if (text === undefined) {
    note(diag.unresolvedModules, `script ${file}`)
    return false
  }
  runGlobal(text, file)
  return true
}

// jQuery's synchronous script requests (what loadScript is made of) are
// answered from the registry and never leave the page. A script that is not in
// it is reported and fails, not fetched.
export function installLoader($) {
  $.ajaxTransport('script', (options) => {
    const file = decodeURIComponent(new URL(options.url, location.href).pathname)
    return {
      send(_headers, complete) {
        if (runRegistered(file)) complete(200, 'OK', { text: '' })
        else complete(404, 'Not Found')
      },
      abort() {}
    }
  })
}

export function markBundle(name) {
  diag.bundle = name
}
