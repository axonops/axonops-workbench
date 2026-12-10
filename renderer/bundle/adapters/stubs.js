// What a bundled page gets for the Node modules it has no use for, and for
// the few it needs a small stand-in of. Each is wrapped by the build as a
// CommonJS module (tools/bundle/build.mjs), so a package that calls the
// module's functions finds them as it would under Node.
import { note } from './unavailable.js'
import { listing, asset } from '../globals.js'

// A module the page cannot have. Every function it hands out fails the way
// the Node call would (the synchronous ones throw, the ones that take a
// callback pass the error to it, the rest reject) and is recorded for the
// smoke probe, so nothing is lost inside the renderer's own try blocks.
export function unavailableModule(name, own) {
  return new Proxy(own || {}, {
    get(target, prop) {
      if (prop in target) return target[prop]
      if (prop === '__esModule' || prop === 'then' || typeof prop === 'symbol') return undefined
      const api = `${name}.${String(prop)}`
      return function () {
        const err = new Error(`${api} is not available in the webview`)
        note(api)
        const last = arguments[arguments.length - 1]
        if (/Sync$/.test(String(prop))) throw err
        if (typeof last === 'function') {
          setTimeout(() => last(err))
          return undefined
        }
        return Promise.reject(err)
      }
    }
  })
}

// The only file system call that works: listing the folders of application
// code the renderer loads its own files from (known at build time).
export function fsModule(name) {
  return unavailableModule(name, {
    readdirSync(folder) {
      const names = listing(folder)
      if (!names) {
        note(`${name}.readdirSync(${folder})`)
        throw new Error(`cannot list ${folder}`)
      }
      return names.slice()
    }
  })
}

// jsonfile reads the language files, which are application resources.
export function jsonfileModule() {
  return {
    readFileSync(file) {
      const value = asset(file)
      if (value === undefined) {
        note(`jsonfile.readFileSync(${file})`)
        throw new Error(`cannot read ${file}`)
      }
      return JSON.parse(JSON.stringify(value))
    }
  }
}

// open: a link or a preview file name goes to the shell:open channel, which
// opens only those and checks them again; any other target is refused.
// Callers do not wait on the result, so a refusal is logged, not left as an
// unhandled rejection.
export function openModule() {
  return function open(target) {
    let request = null
    if (typeof target === 'string') {
      if (/^https?:\/\//i.test(target)) request = { url: target }
      else if (/^preview_item_[0-9a-f]{16}\.[a-z0-9]{2,5}$/.test(target)) request = { preview: target }
    }
    if (request === null) {
      console.warn('Open: this target is not opened')
      return Promise.resolve()
    }
    return window.IPCRenderer.invoke('shell:open', request).catch((error) => console.warn('Open:', (error && error.message) || error))
  }
}

// Just enough of Node's streams for packages that only subclass them to load
// (parse5-parser-stream, used by cheerio). Streaming is not available.
function streamModule() {
  function Stream() {}
  const s = { Stream }
  for (const n of ['Readable', 'Writable', 'Duplex', 'Transform', 'PassThrough']) s[n] = class extends Stream {}
  return s
}

function eventsModule() {
  function EventEmitter() { this._ev = {} }
  EventEmitter.prototype.on = EventEmitter.prototype.addListener = function (n, f) { (this._ev[n] = this._ev[n] || []).push(f); return this }
  EventEmitter.prototype.once = function (n, f) { const self = this; function w() { self.removeListener(n, w); f.apply(self, arguments) } return this.on(n, w) }
  EventEmitter.prototype.off = EventEmitter.prototype.removeListener = function (n, f) { this._ev[n] = (this._ev[n] || []).filter((x) => x !== f); return this }
  EventEmitter.prototype.removeAllListeners = function (n) { if (n) delete this._ev[n]; else this._ev = {}; return this }
  EventEmitter.prototype.emit = function (n) { const a = [].slice.call(arguments, 1), l = (this._ev[n] || []).slice(); l.forEach((f) => { f.apply(null, a) }); return l.length > 0 }
  EventEmitter.EventEmitter = EventEmitter
  return EventEmitter
}

function utilModule() {
  return {
    inherits(c, p) { c.super_ = p; Object.setPrototypeOf(c.prototype, p.prototype) },
    inspect(v) { try { return typeof v === 'string' ? v : JSON.stringify(v) } catch (e) { return String(v) } },
    format() { return [].slice.call(arguments).join(' ') },
    promisify(fn) { return function () { const a = [].slice.call(arguments); return new Promise((res, rej) => { fn.apply(null, a.concat((e, v) => { e ? rej(e) : res(v) })) }) } },
    deprecate(fn) { return fn },
    types: {}
  }
}

function assertModule() {
  const ok = (c, m) => { if (!c) throw new Error(m || 'assertion failed') }
  return Object.assign(ok, { ok })
}

function cryptoModule() {
  return {
    randomFillSync(buf) { return window.crypto.getRandomValues(buf) },
    randomBytes(n) { return window.crypto.getRandomValues(new Uint8Array(n)) },
    randomUUID() { return window.crypto.randomUUID() }
  }
}

// Modules that packages ask for by name and the page gives a stand-in of.
// The names not listed here and not installed are taken from the list in the
// build (unavailable).
export const stand = {
  'v8-compile-cache': () => ({}),
  // Feature-detected by jsPDF (it reads .Worker inside a try); a webview has no worker threads.
  worker_threads: () => ({}),
  stream: streamModule,
  crypto: cryptoModule,
  events: eventsModule,
  util: utilModule,
  assert: assertModule,
  constants: () => ({}),
  process: () => window.process,
  open: openModule,
  jsonfile: jsonfileModule
}
