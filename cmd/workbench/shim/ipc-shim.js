// The renderer's IPCRenderer, over Wails. It moves JSON between the page and
// the two bound methods of the ipc service and keeps the page's listeners; it
// does not look at a payload. Everything about channels (what they accept,
// what answers them) is decided in Go.
(function () {
  'use strict'

  var SERVICE = '__IPC_SERVICE__'
  var PUSH_EVENT = 'ipc:push'
  var WINDOW_LOADED = 'ipc:window-loaded'

  // Facts for the smoke probe. Nothing here changes behaviour. Only a probe
  // build puts them on window: any script of the page could read or rewrite
  // them there. Otherwise they stay in this closure.
  var PROBE = '__PROBE__' === 'true'
  var diag = {
    sent: 0,
    invoked: 0,
    pushed: 0,
    pushes: [],
    unknownChannels: [],
    callErrors: [],
    listenerErrors: [],
    pageErrors: [],
    forgedPushes: 0,
    blockedNavigations: [],
    cspViolations: []
  }
  if (PROBE) window.__ipcDiag = diag
  // The build's platform, for the bundles' "os" adapter (renderer/bundle).
  // env holds the Vault address variables only, which the connection dialog suggests
  window.__goPlatform = Object.freeze({ os: '__GOOS__', arch: '__GOARCH__', env: Object.freeze(__PAGE_ENV__) })

  window.addEventListener('error', function (e) {
    diag.pageErrors.push((e.message || 'error') + (e.filename ? ' @' + e.filename.split('/').slice(-2).join('/') + ':' + e.lineno : ''))
  }, true)
  window.addEventListener('unhandledrejection', function (e) {
    var frame = String(e.reason && e.reason.stack || '').split('\n').filter(function (l) { return /@.*:\d+/.test(l) })[0]
    diag.pageErrors.push('rejection: ' + String(e.reason && e.reason.message || e.reason) + (frame ? ' [' + frame.trim().replace(/wails:\/\/localhost/, '') + ']' : ''))
  })

  // Navigation guard. The top frame stays on the app's origin: a click on a
  // link, a form post, window.open or a script's navigation to another origin
  // is cancelled. Origins are compared as scheme and host, because the origin
  // of a custom scheme is opaque in some engines. This keeps stray links in
  // rendered content from replacing the app; it does not stop a script that
  // already runs in the page (Go's load hook, see windows.go, repairs that).
  var APP_ORIGIN = location.protocol + '//' + location.host

  function foreign(target) {
    try {
      var u = new URL(String(target), location.href)
      if (u.href === 'about:blank') return false
      return u.protocol + '//' + u.host !== APP_ORIGIN
    } catch (e) {
      return true
    }
  }

  function noteBlocked(target) {
    note(diag.blockedNavigations, String(target).slice(0, 100))
  }

  document.addEventListener('click', function (e) {
    var a = e.target && e.target.closest && e.target.closest('a[href]')
    // A download link (data: or blob: URL) does not navigate.
    if (a && !a.hasAttribute('download') && foreign(a.href)) {
      e.preventDefault()
      noteBlocked(a.href)
    }
  }, true)
  document.addEventListener('submit', function (e) {
    var f = e.target
    var action = e.submitter && e.submitter.formAction || f && f.action
    if (action && foreign(action)) {
      e.preventDefault()
      noteBlocked(action)
    }
  }, true)
  var nativeOpen = window.open
  window.open = function (target) {
    if (target !== undefined && target !== '' && foreign(target)) {
      noteBlocked(target)
      return null
    }
    return nativeOpen.apply(window, arguments)
  }
  if (window.navigation && typeof window.navigation.addEventListener === 'function') {
    window.navigation.addEventListener('navigate', function (e) {
      if (e.cancelable && foreign(e.destination.url)) {
        e.preventDefault()
        noteBlocked(e.destination.url)
      }
    })
  }

  // A script the policy refuses is recorded, so a page that loses a script
  // does not fail silently.
  document.addEventListener('securitypolicyviolation', function (e) {
    note(diag.cspViolations, e.violatedDirective + ' ' + String(e.blockedURI).slice(0, 100) + ' @' + String(e.sourceFile || '').split('/').slice(-2).join('/') + ':' + e.lineNumber)
  }, true)

  window.__shimPending = []

  var runtime = import('/wails/runtime.js')
  var listeners = Object.create(null)

  // Start-up pushes the page must not miss. The main page registers its
  // extra-resources-path listener in $(document).ready, which jQuery runs from
  // a timer, and WebKit throttles timers in the hidden main window: the push
  // that answers ipc:window-loaded can arrive first. One that finds no
  // listener is kept and handed to the first listener of its channel.
  var HELD = { 'extra-resources-path': true }
  var held = Object.create(null)

  function note(list, value) {
    if (list.length < 200) list.push(value)
  }

  function fail(channel, err) {
    var msg = String(err && err.message || err)
    if (/unknown channel/.test(msg)) {
      if (diag.unknownChannels.indexOf(channel) < 0) diag.unknownChannels.push(channel)
    }
    note(diag.callErrors, channel + ': ' + msg.slice(0, 200))
  }

  function dispatch(channel, payload) {
    var fns = (listeners[channel] || []).slice()
    for (var i = 0; i < fns.length; i++) {
      try {
        fns[i]({ sender: ipcRenderer }, payload)
      } catch (e) {
        note(diag.listenerErrors, channel + ': ' + String(e && e.message || e))
      }
    }
  }

  function call(method, channel, payload) {
    return runtime.then(function (rt) {
      return rt.Call.ByName(SERVICE + '.' + method, channel, payload === undefined ? null : payload)
    })
  }

  var ipcRenderer = {
    send: function (channel, payload) {
      diag.sent++
      call('Send', channel, payload).then(function (replies) {
        // The replies answer this request: run them after the caller has had
        // the chance to register its listener, as with a real round trip.
        for (var i = 0; i < (replies || []).length; i++) dispatch(replies[i].channel, replies[i].payload)
      }, function (err) { fail(channel, err) })
    },
    invoke: function (channel, payload) {
      diag.invoked++
      return call('Invoke', channel, payload).catch(function (err) {
        fail(channel, err)
        throw err
      })
    },
    on: function (channel, fn) {
      (listeners[channel] = listeners[channel] || []).push(fn)
      if (channel in held) {
        var payload = held[channel]
        delete held[channel]
        // A microtask, not a timer: timers are what the hidden window delays.
        Promise.resolve().then(function () { dispatch(channel, payload) })
      }
      return ipcRenderer
    },
    removeAllListeners: function (channel) {
      if (channel === undefined) listeners = Object.create(null)
      else delete listeners[channel]
      return ipcRenderer
    }
  }
  window.IPCRenderer = ipcRenderer

  // The reduced right-click menu of a text field, as the Electron build's
  // context menu offered: Cut, Copy, Paste and Select All. The shell pops a
  // native menu up whose items run the webview's own editing commands, so the
  // clipboard never passes through the page. A field that has a menu of its own
  // (the code editor) keeps it; password fields offer neither Cut nor Copy.
  // Everywhere else the engine's menu is suppressed, as Electron had none: the
  // page's own handlers (the tree views) still run and open their menus, which
  // a debug build's engine menu would otherwise cover. Only the main window may
  // ask for a menu.
  function editMenuItems(target) {
    var field = target && typeof target.closest === 'function' ? target.closest('input, textarea, [contenteditable=""], [contenteditable="true"]') : null
    if (!field || field.closest('.monaco-editor')) return null
    var isInput = field.tagName === 'INPUT'
    if (isInput && ['text', 'search', 'url', 'tel', 'email', 'password', 'number'].indexOf((field.type || 'text').toLowerCase()) < 0) return null
    var secret = isInput && field.type === 'password'
    var editable = !field.readOnly && !field.disabled
    var selected
    try {
      selected = isInput || field.tagName === 'TEXTAREA' ? field.selectionStart !== field.selectionEnd : String(window.getSelection()).length > 0
    } catch (e) {
      // Input types without a selection range (number, email in some engines)
      selected = String(window.getSelection()).length > 0
    }
    var items = []
    if (editable && selected && !secret) items.push({ label: 'Cut', role: 'cut' })
    if (selected && !secret) items.push({ label: 'Copy', role: 'copy' })
    if (editable) items.push({ label: 'Paste', role: 'paste' })
    items.push({ label: 'Select All', role: 'selectAll' })
    return items
  }

  if (!/\/intro\.html$/.test(location.pathname)) {
    document.addEventListener('contextmenu', function (e) {
      var items = editMenuItems(e.target)
      if (!items) {
        e.preventDefault()
        return
      }
      // The engine's own menu (and the framework's) is replaced by this one.
      e.preventDefault()
      e.stopImmediatePropagation()
      window.IPCRenderer.send('show-context-menu', { items: items, x: Math.max(0, Math.round(e.clientX)), y: Math.max(0, Math.round(e.clientY)) })
    }, true)
  }

  // Messages the Go side starts arrive as one Wails event. Wails delivers an
  // event any page emitted to every window, with the emitting window's name
  // as the sender; Go's own pushes have none. An event with a sender is a page
  // pretending to be Go, so it is dropped.
  function onPush(ev) {
    var d = ev && ev.data
    if (!ev || ev.sender || !d || typeof d.channel !== 'string') {
      if (ev && ev.sender) diag.forgedPushes++
      return
    }
    diag.pushed++
    if (diag.pushes.length < 200) diag.pushes.push(d.channel)
    if (HELD[d.channel] === true && !(listeners[d.channel] || []).length) {
      held[d.channel] = d.payload
      return
    }
    dispatch(d.channel, d.payload)
  }
  if (PROBE) diag.onPush = onPush

  runtime.then(function (rt) {
    rt.Events.On(PUSH_EVENT, onPush)
  }).then(function () {
    // Electron pushed the extra-resources path when the page had loaded.
    // Telling Go here, after the push listener exists, cannot lose it.
    // Adapters that need data before the page's own start-up (the config
    // snapshot) add a promise to __shimPending; the page is not told it has
    // loaded until they settle.
    var loaded = function () {
      Promise.all(window.__shimPending || []).then(function () { ipcRenderer.send(WINDOW_LOADED) })
    }
    if (document.readyState === 'complete') loaded()
    else window.addEventListener('load', loaded)
  })
})()
