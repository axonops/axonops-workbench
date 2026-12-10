// Transitional adapter for the renderer's Node globals (require, __dirname,
// process, global) until the renderer is moved to ES modules and a bundler
// (#1108). It is not part of the IPC layer and is meant to be deleted.
//
// require(): built-in table first, then files served under the same names the
// source tree has on disk (loaded synchronously, as CommonJS), then
// node_modules lookup. Anything it cannot load is recorded in
// window.__ipcDiag.unresolvedModules and throws, so nothing fails silently
// inside the renderer's own try/catch blocks.
(function () {
  'use strict'

  // Only a probe build has the shim's diagnostics on window; otherwise these
  // lists are kept here and read by no one.
  var diag = window.__ipcDiag || {}
  diag.unresolvedModules = []
  diag.unavailableApis = []
  diag.moduleErrors = []
  diag.modulesLoaded = 0
  // The smoke probe reports whether a page was given this loader.
  diag.nodeCompat = true

  var GOOS = '__GOOS__'
  var PLATFORMS = { linux: 'linux', darwin: 'darwin', windows: 'win32' }
  var platform = PLATFORMS[GOOS] || GOOS

  window.global = window
  window.process = window.process || {
    platform: platform,
    arch: '__GOARCH__',
    env: (window.__goPlatform && window.__goPlatform.env) || {},
    versions: {},
    argv: [],
    cwd: function () { return '/' },
    nextTick: function (fn) { var a = [].slice.call(arguments, 1); Promise.resolve().then(function () { fn.apply(null, a) }) }
  }

  // The first frame of the stack that is not this file, the shim or a package:
  // "function@/path", without origin or position. Scripts the page evaluates
  // report the page itself as their file, so the function name is the useful
  // part.
  function callerOf(stack) {
    var lines = String(stack || '').split('\n')
    for (var i = 0; i < lines.length; i++) {
      var m = /^([^@]*)@(?:wails|http)[^/]*\/\/[^/]*(\/[^:]+)/.exec(lines[i].trim())
      if (m && m[2].indexOf('/shim/') !== 0 && m[2].indexOf('/node_modules/') !== 0) return (m[1] || 'anonymous') + '@' + m[2]
    }
    return 'unknown'
  }

  function used(api) {
    note(diag.unavailableApis, api + ' <- ' + callerOf(new Error().stack))
  }

  function note(list, v) {
    if (list.indexOf(v) < 0 && list.length < 200) list.push(v)
  }

  // ---- path (POSIX semantics: the page's file names are URL paths) ----
  function normalizeParts(parts, absolute) {
    var out = []
    for (var i = 0; i < parts.length; i++) {
      var p = parts[i]
      if (p === '' || p === '.') continue
      if (p === '..') {
        if (out.length && out[out.length - 1] !== '..') out.pop()
        else if (!absolute) out.push('..')
      } else out.push(p)
    }
    return out
  }
  var path = {
    sep: '/',
    delimiter: ':',
    normalize: function (p) {
      var abs = p.charAt(0) === '/'
      var r = normalizeParts(p.split('/'), abs).join('/')
      return (abs ? '/' : '') + r || (abs ? '/' : '.')
    },
    join: function () {
      var parts = [].filter.call(arguments, function (a) { return a !== '' && a != null })
      if (!parts.length) return '.'
      return path.normalize(parts.join('/'))
    },
    resolve: function () {
      var r = ''
      for (var i = arguments.length - 1; i >= 0 && r.charAt(0) !== '/'; i--) {
        if (arguments[i]) r = arguments[i] + (r ? '/' + r : '')
      }
      if (r.charAt(0) !== '/') r = '/' + r
      return path.normalize(r)
    },
    dirname: function (p) {
      var i = p.replace(/\/+$/, '').lastIndexOf('/')
      return i < 0 ? '.' : i === 0 ? '/' : p.slice(0, i)
    },
    basename: function (p, ext) {
      var b = p.replace(/\/+$/, '').split('/').pop()
      return ext && b.slice(-ext.length) === ext ? b.slice(0, -ext.length) : b
    },
    extname: function (p) {
      var b = path.basename(p), i = b.lastIndexOf('.')
      return i <= 0 ? '' : b.slice(i)
    },
    isAbsolute: function (p) { return p.charAt(0) === '/' },
    relative: function (from, to) {
      var f = normalizeParts(path.resolve(from).split('/'), true)
      var t = normalizeParts(path.resolve(to).split('/'), true)
      var i = 0
      while (i < f.length && i < t.length && f[i] === t[i]) i++
      return f.slice(i).map(function () { return '..' }).concat(t.slice(i)).join('/')
    }
  }
  path.posix = path

  // ---- modules the page cannot have; every use is recorded ----
  function unavailable(name) {
    var target = {}
    return new Proxy(target, {
      get: function (_, prop) {
        if (prop === '__esModule' || prop === 'then' || typeof prop === 'symbol') return undefined
        var api = name + '.' + String(prop)
        // Fail the way the Node call would: synchronous calls throw, calls
        // with a callback pass the error to it, the rest reject.
        return function () {
          var err = new Error(api + ' is not available in the webview')
          used(api)
          var last = arguments[arguments.length - 1]
          if (/Sync$/.test(String(prop))) throw err
          if (typeof last === 'function') { setTimeout(function () { last(err) }); return }
          return Promise.reject(err)
        }
      }
    })
  }

  // The one file system call that works: listing the folders of application
  // code the renderer loads its own scripts from (served read-only by the asset
  // handler). Every other call is reported and throws.
  function withListing(name) {
    var base = unavailable(name)
    var readdirSync = function (p) {
      var x = new XMLHttpRequest()
      x.open('GET', '/__ls/' + String(p).replace(/^\/+/, ''), false)
      x.send()
      if (x.status !== 200) {
        used(name + '.readdirSync(' + p + ')')
        throw new Error('cannot list ' + p)
      }
      return JSON.parse(x.responseText)
    }
    return new Proxy({}, {
      get: function (_, prop) { return prop === 'readdirSync' ? readdirSync : base[prop] }
    })
  }

  var builtin = {
    path: path,
    electron: {
      ipcRenderer: window.IPCRenderer,
      webUtils: unavailable('electron.webUtils')
    },
    'v8-compile-cache': {},
    // Feature-detected by jsPDF (it reads .Worker inside a try); a webview has no worker threads.
    worker_threads: {},
    os: {
      platform: function () { return platform },
      arch: function () { return '__GOARCH__' },
      EOL: '\n',
      homedir: function () { used('os.homedir'); return '' },
      tmpdir: function () { used('os.tmpdir'); return '' },
      release: function () { return '' },
      type: function () { return platform === 'win32' ? 'Windows_NT' : platform === 'darwin' ? 'Darwin' : 'Linux' }
    },
    // Just enough of Node's streams for packages that only subclass them to
    // load (parse5-parser-stream, used by cheerio). Streaming is not available.
    stream: (function () {
      function Stream() {}
      var s = { Stream: Stream }
      ;['Readable', 'Writable', 'Duplex', 'Transform', 'PassThrough'].forEach(function (n) {
        s[n] = class extends Stream {}
      })
      return s
    })(),
    crypto: {
      randomFillSync: function (buf) { return window.crypto.getRandomValues(buf) },
      randomBytes: function (n) { return window.crypto.getRandomValues(new Uint8Array(n)) },
      randomUUID: function () { return window.crypto.randomUUID() }
    },
    process: window.process,
    events: (function () {
      function EventEmitter() { this._ev = {} }
      EventEmitter.prototype.on = EventEmitter.prototype.addListener = function (n, f) { (this._ev[n] = this._ev[n] || []).push(f); return this }
      EventEmitter.prototype.once = function (n, f) { var self = this; function w() { self.removeListener(n, w); f.apply(self, arguments) } return this.on(n, w) }
      EventEmitter.prototype.off = EventEmitter.prototype.removeListener = function (n, f) { this._ev[n] = (this._ev[n] || []).filter(function (x) { return x !== f }); return this }
      EventEmitter.prototype.removeAllListeners = function (n) { if (n) delete this._ev[n]; else this._ev = {}; return this }
      EventEmitter.prototype.emit = function (n) { var a = [].slice.call(arguments, 1), l = (this._ev[n] || []).slice(); l.forEach(function (f) { f.apply(null, a) }); return l.length > 0 }
      EventEmitter.EventEmitter = EventEmitter
      return EventEmitter
    })(),
    util: {
      inherits: function (c, p) { c.super_ = p; Object.setPrototypeOf(c.prototype, p.prototype) },
      inspect: function (v) { try { return typeof v === 'string' ? v : JSON.stringify(v) } catch (e) { return String(v) } },
      format: function () { return [].slice.call(arguments).join(' ') },
      promisify: function (fn) { return function () { var a = [].slice.call(arguments); return new Promise(function (res, rej) { fn.apply(null, a.concat(function (e, v) { e ? rej(e) : res(v) })) }) } },
      deprecate: function (fn) { return fn },
      types: {}
    },
    assert: Object.assign(function (c, m) { if (!c) throw new Error(m || 'assertion failed') }, { ok: function (c, m) { if (!c) throw new Error(m || 'assertion failed') } }),
    http: unavailable('http'),
    https: unavailable('https'),
    tls: unavailable('tls'),
    dns: unavailable('dns'),
    // RSA is done by the crypto service in Go; the renderer's own use of it is
    // being removed, so any call is reported.
    'node-rsa': unavailable('node-rsa'),
    undici: unavailable('undici'),
    constants: {},
    'graceful-fs': unavailable('graceful-fs'),
    // The language files are application resources served read-only, like the
    // scripts; jsonfile reads nothing else.
    jsonfile: {
      readFileSync: function (p) {
        var text = fetchText('/' + String(p).replace(/^\/+/, ''))
        if (text === null) { used('jsonfile.readFileSync(' + p + ')'); throw new Error('cannot read ' + p) }
        return JSON.parse(text)
      }
    },
    fs: withListing('fs'),
    'fs-extra': withListing('fs-extra'),
    child_process: unavailable('child_process'),
    'node-cmd': unavailable('node-cmd'),
    // keytar's calls become three internal channels; the service-name to slot
    // mapping and the null-when-missing answer are decided in Go. keytar's
    // listing call has no counterpart on purpose (the keychain service never
    // lists), so it is reported as unavailable.
    keytar: (function () {
      var listing = unavailable('keytar')
      // The keychain service answers a failed OS keychain (on Linux, no Secret
      // Service running) with the fixed text "keychain: unavailable". The
      // renderer swallows most keytar errors, so say it once in a while here.
      // Nothing is kept anywhere else: the secret is not saved.
      var lastNotice = 0
      function noticeOnUnavailable(err) {
        try {
          if (/keychain: unavailable/.test(String(err && err.message || err)) && Date.now() - lastNotice > 30000) {
            lastNotice = Date.now()
            showToast(I18next.capitalize(I18next.t('keychain')), I18next.capitalizeFirstLetter(I18next.t('the system keychain is not available, so the secrets could not be saved. Start a keyring service such as GNOME Keyring or KWallet and try again')) + '.', 'failure')
          }
        } catch (e) {}
        throw err
      }
      return {
        findPassword: function (service) { return window.IPCRenderer.invoke('keytar:find', { service: service, account: '' }).catch(noticeOnUnavailable) },
        setPassword: function (service, account, password) { return window.IPCRenderer.invoke('keytar:set', { service: service, account: account, password: password }).catch(noticeOnUnavailable) },
        deletePassword: function (service, account) { return window.IPCRenderer.invoke('keytar:delete', { service: service, account: account }).catch(noticeOnUnavailable) },
        findCredentials: listing.findCredentials,
        getPassword: listing.getPassword
      }
    })(),
    'better-sqlite3': unavailable('better-sqlite3'),
    ssh2: unavailable('ssh2'),
    'port-get': unavailable('port-get'),
    'sudo-prompt': unavailable('sudo-prompt'),
    // The "open" package probes /proc/version for WSL as it loads, which a
    // webview cannot read. A link or a preview file name goes to the shell:open
    // channel, which opens only those and checks them again; any other target
    // (a folder, a path) is refused.
    open: function open(target) {
      if (typeof target === 'string') {
        if (/^https?:\/\//i.test(target))
          return window.IPCRenderer.invoke('shell:open', { url: target })
        if (/^preview_item_[0-9a-f]{16}\.[a-z0-9]{2,5}$/.test(target))
          return window.IPCRenderer.invoke('shell:open', { preview: target })
      }
      return Promise.reject(new Error('this target is not opened'))
    },
    // The machine ID comes from the machine:id channel (see getMachineID); the
    // package's own call is reported.
    'node-machine-id': unavailable('node-machine-id'),
    net: unavailable('net'),
    zlib: unavailable('zlib')
  }

  // ---- CommonJS loader over sync XHR ----
  var cache = {}

  function fetchText(url) {
    var x = new XMLHttpRequest()
    x.open('GET', url, false)
    try { x.send() } catch (e) { return null }
    return x.status === 200 ? x.responseText : null
  }

  function tryFile(p) {
    var cands = [p, p + '.js', p + '.json', p + '/index.js']
    for (var i = 0; i < cands.length; i++) {
      if (/\/$/.test(cands[i])) continue
      var src = fetchText(cands[i])
      if (src !== null && !(cands[i] === p && /\/$/.test(p))) return { url: cands[i], src: src }
    }
    return null
  }

  // Conditions that count in a package's "exports" (Node's CommonJS rules, in
  // the order the package lists them). "browser" is deliberately not one: it
  // often points at an ES module, which this loader cannot run. The few
  // packages that need their browser build are named in browserBuild.
  var ACTIVE = { node: true, require: true, default: true }
  var browserBuild = { axios: 'axios/dist/browser/axios.cjs' }

  function pickTarget(t) {
    if (typeof t === 'string') return t
    if (Array.isArray(t)) {
      for (var i = 0; i < t.length; i++) { var r = pickTarget(t[i]); if (r) return r }
      return null
    }
    if (t && typeof t === 'object') {
      var keys = Object.keys(t)
      for (var k = 0; k < keys.length; k++) {
        if (ACTIVE[keys[k]]) {
          var r2 = pickTarget(t[keys[k]])
          if (r2) return r2
        }
      }
    }
    return null
  }

  function exportsTarget(exp, sub) {
    if (typeof exp === 'string' || Array.isArray(exp) || (exp && !Object.keys(exp).some(function (k) { return k.charAt(0) === '.' }))) {
      return sub === '.' ? pickTarget(exp) : null
    }
    if (Object.prototype.hasOwnProperty.call(exp, sub)) return pickTarget(exp[sub])
    var keys = Object.keys(exp)
    for (var i = 0; i < keys.length; i++) {
      var star = keys[i].indexOf('*')
      if (star < 0) continue
      var pre = keys[i].slice(0, star), post = keys[i].slice(star + 1)
      if (sub.indexOf(pre) === 0 && sub.length >= pre.length + post.length && sub.slice(sub.length - post.length) === post) {
        var t = pickTarget(exp[keys[i]])
        return t && t.split('*').join(sub.slice(pre.length, sub.length - post.length))
      }
    }
    return null
  }

  // dir is the package folder, sub is "." or "./path".
  function tryPackage(dir, sub) {
    sub = sub || '.'
    var pkgText = fetchText(dir + '/package.json')
    var pkg = null
    try { pkg = pkgText !== null ? JSON.parse(pkgText) : null } catch (e) {}
    if (pkg && pkg.exports) {
      var t = exportsTarget(pkg.exports, sub)
      if (t) return tryFile(path.join(dir, t))
    }
    if (sub !== '.') return tryFile(path.join(dir, sub)) || tryPackage(path.join(dir, sub), '.')
    if (pkg) {
      var main = pkg.main
      if (main) {
        var f = tryFile(path.join(dir, main))
        if (f) return f
      }
    }
    return tryFile(dir + '/index.js')
  }

  function splitPackage(request) {
    var parts = request.split('/')
    var n = request.charAt(0) === '@' ? 2 : 1
    return { name: parts.slice(0, n).join('/'), sub: parts.length > n ? './' + parts.slice(n).join('/') : '.' }
  }

  function resolveFrom(fromDir, request) {
    if (request.charAt(0) === '.' || request.charAt(0) === '/') {
      var abs = path.resolve(fromDir, request)
      var key = abs.replace(/\.js$/, '')
      if (Object.prototype.hasOwnProperty.call(overrides, key)) return tryFile(overrides[key])
      return tryFile(abs) || tryPackage(abs, '.')
    }
    if (Object.prototype.hasOwnProperty.call(browserBuild, request)) request = browserBuild[request]
    var sp = splitPackage(request)
    for (var dir = fromDir; ; dir = path.dirname(dir)) {
      var base = dir === '/' ? '' : dir
      var hit = tryPackage(base + '/node_modules/' + sp.name, sp.sub)
      if (hit) return hit
      if (dir === '/' || dir === '.') return null
    }
  }

  // Modules of the Electron main process that the renderer used to load
  // directly, replaced by adapters over the Go services.
  var overrides = {
    '/custom_modules/main/config': '/shim/main-config.js',
    '/custom_modules/main/logging': '/shim/main-logging.js'
  }

  function makeRequire(fromDir, fromName) {
    var req = function (request) {
      if (request.slice(0, 5) === 'node:') request = request.slice(5)
      if (Object.prototype.hasOwnProperty.call(builtin, request)) return builtin[request]
      var found = resolveFrom(fromDir, request)
      if (!found) {
        note(diag.unresolvedModules, request + ' (from ' + fromName + ')')
        var e = new Error("Cannot find module '" + request + "'")
        e.code = 'MODULE_NOT_FOUND'
        throw e
      }
      if (cache[found.url]) return cache[found.url].exports
      var m = { exports: {}, id: found.url, filename: found.url }
      cache[found.url] = m
      diag.modulesLoaded++
      if (/\.json$/.test(found.url)) {
        m.exports = JSON.parse(found.src)
        return m.exports
      }
      var dir = path.dirname(found.url)
      try {
        var fn = new Function('exports', 'require', 'module', '__filename', '__dirname',
          found.src + '\n//# sourceURL=' + found.url)
        fn.call(m.exports, m.exports, makeRequire(dir, found.url), m, found.url, dir)
      } catch (err) {
        delete cache[found.url]
        note(diag.moduleErrors, found.url + ': ' + String(err && err.message || err).slice(0, 120))
        throw err
      }
      return m.exports
    }
    req.resolve = function (request) {
      var f = resolveFrom(fromDir, request)
      if (!f) throw new Error("Cannot find module '" + request + "'")
      return f.url
    }
    return req
  }

  // The page's scripts see __dirname as the folder of the page, as they do in
  // Electron with node integration.
  window.__dirname = path.dirname(location.pathname)
  window.__filename = location.pathname
  var nodeRequire = makeRequire(window.__dirname, location.pathname)
  window.nodeRequire = nodeRequire

  // Monaco's AMD loader (init.js loads it) assigns its own function to
  // window.require. Both have to keep working: AMD calls pass an array of
  // module ids, Node calls a string. The assignment is caught and the two are
  // told apart by their first argument.
  var amdRequire = null
  var dispatcher = function (first) {
    if (typeof first === 'string' && amdRequire === null) return nodeRequire(first)
    if (typeof first === 'string') return nodeRequire(first)
    return amdRequire.apply(this, arguments)
  }
  Object.defineProperty(window, 'require', {
    configurable: true,
    get: function () {
      if (amdRequire) {
        // AMD's own members (config, getConfig, ...) stay reachable.
        Object.keys(amdRequire).forEach(function (k) { dispatcher[k] = amdRequire[k] })
      }
      return dispatcher
    },
    set: function (v) { amdRequire = v }
  })
  window.require.resolve = nodeRequire.resolve

  // Buffer comes from the "buffer" package (a transitive dependency), loaded
  // on first use.
  Object.defineProperty(window, 'Buffer', {
    configurable: true,
    get: function () {
      var B = window.require('buffer').Buffer
      Object.defineProperty(window, 'Buffer', { value: B, configurable: true, writable: true })
      return B
    }
  })

  // Needs to run before the page reports it has loaded.
  if (/\/index\.html$/.test(location.pathname)) nodeRequire('/shim/main-config.js')
})()
