// Smoke probe page script (probe builds only). Runs first in every page, waits
// for the page to get as far as it can, runs a few real channels end to end
// and reports what it saw to Go. It adds no behaviour to the page.
(function () {
  'use strict'

  var win = /\/intro\.html$/.test(location.pathname) ? 'intro' : 'main'
  var checks = []
  var reported = false

  // The handshake closes the intro as soon as the main window is up, which the
  // bundled page can beat the intro's own checks to. The intro's "loaded" is
  // held until the intro has reported.
  var heldLoaded = []
  if (win === 'intro' && window.IPCRenderer) {
    var send = window.IPCRenderer.send
    window.IPCRenderer.send = function (channel) {
      if (channel === 'loaded' && !reported) { heldLoaded.push(arguments); return }
      return send.apply(this, arguments)
    }
  }

  function add(name, status, detail) {
    checks.push({ name: win + '.' + name, status: status ? 'pass' : 'fail', detail: detail === undefined ? '' : String(detail).slice(0, 300) })
  }
  function info(name, detail) {
    checks.push({ name: win + '.' + name, status: 'info', detail: String(detail).slice(0, 300) })
  }
  function sleep(ms) { return new Promise(function (r) { setTimeout(r, ms) }) }
  function size(sel) {
    var el = document.querySelector(sel)
    if (!el) return null
    var b = el.getBoundingClientRect()
    return { w: Math.round(b.width), h: Math.round(b.height) }
  }
  function nonZero(s) { return !!s && s.w > 0 && s.h > 0 }

  async function call(method) {
    var rt = await import('/wails/runtime.js')
    return rt.Call.ByName.apply(rt.Call, ['main.ProbeService.' + method].concat([].slice.call(arguments, 1)))
  }

  function log(msg) {
    import('/wails/runtime.js').then(function (rt) { rt.Call.ByName('main.ProbeService.Log', win, String(msg)) })
  }
  window.__probeLog = log

  async function report() {
    if (reported) return
    reported = true
    var rt = await import('/wails/runtime.js')
    var diag = window.__ipcDiag
    await rt.Call.ByName('main.ProbeService.Report', win, JSON.stringify({
      window: win,
      checks: checks,
      diag: {
        unknownChannels: diag.unknownChannels,
        unresolvedModules: diag.unresolvedModules || [],
        unavailableApis: diag.unavailableApis || [],
        moduleErrors: diag.moduleErrors || [],
        pageErrors: diag.pageErrors,
        callErrors: diag.callErrors,
        listenerErrors: diag.listenerErrors,
        cspViolations: diag.cspViolations,
        blockedNavigations: diag.blockedNavigations,
        pushes: diag.pushes,
        modulesLoaded: diag.modulesLoaded,
        bundle: diag.bundle || '',
        nodeCompat: !!diag.nodeCompat
      }
    }))
    heldLoaded.forEach(function (args) { window.IPCRenderer.send.apply(window.IPCRenderer, args) })
  }

  // The probe's own refusal checks are recorded by the shim like any rejected
  // call; they are taken out of the list once checked, so what is left in it
  // came from the page.
  function consumeCallError(re) {
    var errs = window.__ipcDiag.callErrors
    for (var i = 0; i < errs.length; i++) {
      if (re.test(errs[i])) { errs.splice(i, 1); return true }
    }
    return false
  }

  function rejects(promise, re) {
    return promise.then(function () { return 'resolved' }, function (e) {
      var m = String(e && e.message || e)
      return re.test(m) ? 'ok' : 'wrong error: ' + m
    })
  }

  // ---- security: pushes, headers, policy, navigation (both windows) ----
  async function until(fn, ms) {
    var end = Date.now() + ms
    while (!fn() && Date.now() < end) await sleep(50)
    return fn()
  }

  // waitFor polls by the clock (a loop counted in sleeps stretches when the
  // machine is busy or the page's timers are throttled) and returns the last
  // answer. Unlike until it calls fn once more only while it is falsy.
  async function waitFor(fn, ms) {
    var end = Date.now() + ms
    var v = fn()
    while (!v && Date.now() < end) {
      await sleep(50)
      v = fn()
    }
    return v
  }

  async function securityProbe() {
    var diag = window.__ipcDiag
    var rt = await import('/wails/runtime.js')

    // Forged push, the shim's own check: an event that carries a sender is
    // given to the shim's handler directly, so the host cannot be what stops
    // it. The listener must not run and the shim must count it.
    var direct = 0
    window.IPCRenderer.on('probe:forged-direct', function () { direct++ })
    var before = diag.forgedPushes
    diag.onPush({ sender: 'intro', data: { channel: 'probe:forged-direct', payload: 1 } })
    add('forged-push-dropped-by-shim', direct === 0 && diag.forgedPushes === before + 1, 'listener calls=' + direct + ' forged=' + (diag.forgedPushes - before))
    // The shim still delivers a push without a sender.
    diag.onPush({ data: { channel: 'probe:forged-direct', payload: 1 } })
    add('push-without-sender-delivered', direct === 1, 'listener calls=' + direct)

    // Forged push, end to end: this page emits the event name Go uses. Wails
    // sends it to every window with this window as the sender. Waiting for
    // the shim to count it proves the event arrived; the listener must still
    // not have run.
    var wire = 0
    window.IPCRenderer.on('probe:forged', function () { wire++ })
    before = diag.forgedPushes
    await rt.Events.Emit('ipc:push', { channel: 'probe:forged', payload: 1 })
    var seen = await until(function () { return diag.forgedPushes > before }, 20000)
    add('forged-push-dropped-end-to-end', seen && wire === 0, 'arrived=' + seen + ' listener calls=' + wire)

    // Headers on a script, a missing file and the page itself.
    for (var u of ['/shim/ipc-shim.js', '/no/such/file', location.pathname]) {
      var r = await fetch(u)
      var csp = r.headers.get('content-security-policy') || ''
      add('headers ' + u, r.headers.get('x-content-type-options') === 'nosniff' && /(^|; )default-src 'self'/.test(csp) && !/script-src[^;]*https?:\/\/(?!wails\.localhost)/.test(csp), 'status=' + r.status + ' nosniff=' + r.headers.get('x-content-type-options'))
    }

    // The policy is enforced by this engine: a remote script and a request to
    // another origin are refused (the violation is recorded by the shim).
    // (A script element would also raise an error event, which the shim
    // records as a page error; a dynamic import only rejects.)
    var imported = await import('https://probe-csp.invalid/m.js').then(function () { return 'resolved' }, function () { return 'refused' })
    var fetched = await fetch('https://probe-csp.invalid/x').then(function () { return 'resolved' }, function () { return 'refused' })
    var blocked = await until(function () {
      return diag.cspViolations.some(function (v) { return /script-src.*probe-csp\.invalid/.test(v) }) &&
        diag.cspViolations.some(function (v) { return /connect-src.*probe-csp\.invalid/.test(v) })
    }, 20000)
    add('csp-blocks-remote-script-and-fetch', blocked && fetched === 'refused' && imported === 'refused', 'fetch=' + fetched + ' import=' + imported + ' violations=' + JSON.stringify(diag.cspViolations.filter(function (v) { return /probe-csp/.test(v) })))

    // Navigation guard: a click on a link to another origin and window.open
    // leave the page where it is.
    var here = location.href
    var a = document.createElement('a')
    a.href = 'https://probe-nav.invalid/'
    document.body.appendChild(a)
    a.click()
    a.remove()
    var opened = window.open('https://probe-nav.invalid/other')
    await waitFor(function () { return diag.blockedNavigations.length >= 2 }, 10000)
    add('navigation-guard-keeps-top-frame', location.href === here && opened === null && diag.blockedNavigations.length >= 2, 'href=' + location.href + ' opened=' + opened + ' blocked=' + diag.blockedNavigations.length)
  }

  // ---- intro window: the config get round trip, and a window restriction ----
  async function introProbe() {
    var ack = null
    window.IPCRenderer.on('cassandra-copyright-acknowledged', function (_, v) { ack = v })
    var scenario = await call('Scenario')
    await waitFor(function () { return ack !== null }, 40000)
    add('config-get-round-trip', ack === (scenario !== 'fresh'), 'acknowledged=' + ack + ' scenario=' + scenario)
    if (scenario === 'fresh') {
      // The notice is shown: acknowledge it as a person would. The intro then
      // sends cassandra-copyright-acknowledged:true and loaded by itself.
      var box = document.getElementById('cassandraCopyrightAcknowledged')
      box.checked = true
      box.dispatchEvent(new Event('change'))
    }
    await waitFor(function () { return nonZero(size('center')) }, 15000)
    add('paint', nonZero(size('center')), JSON.stringify(size('center')))
    add('main-only-channel-refused', (await rejects(window.IPCRenderer.invoke('logging:get:info'), /not available to this window/)) === 'ok' && consumeCallError(/^logging:get:info: .*not available to this window/))
    await report()
  }


  // ---- webview scenario: frames and web windows for the AxonOps pages ----
  async function webviewProbe() {
    var cfg = JSON.parse(await call('WebviewConfig'))
    var ipc = window.IPCRenderer
    var diag = window.__ipcDiag
    var fact = function (who, k) { return call('WebviewFact', who, k) }
    var pollAsync = async function (fn, ms) {
      var end = Date.now() + ms, v = await fn()
      while (!v && Date.now() < end) { await sleep(200); v = await fn() }
      return v
    }
    var waitFact = function (who, k) { return pollAsync(function () { return fact(who, k) }, 30000) }

    // The page's policy: frame-src names the exact origins and nothing else.
    var csp = (await fetch('/renderer/views/index.html')).headers.get('content-security-policy') || ''
    var fs = (/frame-src ([^;]*)/.exec(csp) || [])[1] || ''
    add('wv.csp-frame-src-exact', fs.split(' ').indexOf("'self'") === 0 && fs.indexOf(cfg.base) >= 0 && fs.indexOf('http://localhost:' + cfg.port) >= 0 &&
      fs.indexOf('https://dash.axonops.cloud') >= 0 && fs.indexOf('ai.axonops.cloud') < 0 && fs.indexOf('*') < 0, fs)

    // The renderer's own helper makes the frame and the button.
    var pane = $('<div class="tab-pane show active" tab="axonops-integration" style="position:fixed;left:30px;top:30px;width:760px;height:430px;z-index:99999;background:#fff;border:2px solid #0e8cc4"><webview></webview><div class="axonops-webview-actions"></div></div>').appendTo('body')
    var workarea = $('<div></div>').appendTo('body').append(pane)
    var frame = axonOpsFrame.tab(workarea)
    axonOpsFrame.addOpenButton(pane.find('div.axonops-webview-actions'), frame)
    add('wv.frame-is-sandboxed', frame.is('iframe') && frame.attr('sandbox') === 'allow-scripts allow-same-origin allow-forms allow-popups' && frame.attr('referrerpolicy') === 'no-referrer' && pane.children('webview').length === 0,
      'sandbox=' + frame.attr('sandbox') + ' referrerpolicy=' + frame.attr('referrerpolicy'))
    axonOpsFrame.load(frame, cfg.base + '/dash?who=frame' + cfg.query)
    var loaded = await waitFact('frame', 'done')
    add('wv.frame-loads-the-page', loaded === 'yes', 'done=' + loaded)

    // Reload by setting the address again.
    var before = await call('WebviewHits', '/dash?frame')
    axonOpsFrame.reload(frame)
    var reloaded = await pollAsync(async function () { var n = await call('WebviewHits', '/dash?frame'); return n > before ? n : 0 }, 20000)
    add('wv.reload-by-setting-src', reloaded > before, 'hits ' + before + ' -> ' + reloaded)

    // A frame to an origin the policy does not list is refused by the engine.
    var blocked = $('<iframe style="position:fixed;left:800px;top:30px;width:200px;height:100px;z-index:99999" sandbox="allow-scripts" src="http://probe-frame.invalid/x"></iframe>').appendTo('body')
    var refused = await waitFor(function () { return diag.cspViolations.some(function (v) { return /frame-src.*probe-frame\.invalid/.test(v) }) }, 20000)
    add('wv.unlisted-origin-frame-refused', !!refused, JSON.stringify(diag.cspViolations.filter(function (v) { return /probe-frame/.test(v) })))
    blocked.remove()

    // The local cluster view.
    var lc = $('<div style="position:fixed;left:800px;top:150px;width:420px;height:300px;z-index:99999;background:#fff;border:2px solid #0e8cc4"></div>').appendTo('body')
    axonOpsFrame.localCluster(lc, cfg.base + '/dash?who=local' + cfg.query)
    add('wv.local-cluster-frame-loads', (await waitFact('local', 'done')) === 'yes', '')

    // Open in window: the button of the helper, then webview:open in Go.
    var btn = pane.find('div.axonops-webview-actions div[action="open-window"]')
    add('wv.open-button-added', btn.length === 1, 'buttons=' + btn.length)
    var windowsBefore = await call('WebviewWindows')
    frame.data('address', cfg.base + '/dash?who=window&nav=1' + cfg.query)
    btn.trigger('click')
    var shown = await waitFact('window', 'done')
    var count = await call('WebviewWindows')
    add('wv.open-in-window', shown === 'yes' && count === windowsBefore + 1, 'done=' + shown + ' windows=' + windowsBefore + ' -> ' + count)

    // Refused addresses, through the real channel.
    var bad = ['https://evil.example.test/', 'http://' + cfg.base.split('//')[1].replace(/:\d+$/, ':1') + '/', 'file:///etc/passwd', 'https://dash.axonops.cloud@evil.example.test/', cfg.base.replace('http://', 'http://user:pw@')]
    var refusedAll = true, detail = []
    for (var i = 0; i < bad.length; i++) {
      await sleep(600)
      var res = await rejects(ipc.invoke('webview:open', { url: bad[i] }), /address not allowed in a web window/)
      consumeCallError(/^webview:open: /)
      if (res !== 'ok') { refusedAll = false; detail.push(bad[i] + ' -> ' + res) }
    }
    var after = await call('WebviewWindows')
    add('wv.refused-addresses', refusedAll && after === count, detail.join(' | ') + ' windows=' + after)

    // The window's navigation guard: it leaves the origin it was opened on,
    // and the page there should be gone (no more pings) a few seconds later.
    var reached = await pollAsync(function () { return call('WebviewHits', '/other?window-nav') }, 20000)
    await sleep(4000)
    var still = await call('WebviewAlive')
    add('wv.window-leaves-no-page-on-another-origin', reached > 0 && still === 0, 'other origin served ' + reached + ' times, pings in the last 2s=' + still)
    // Leave the windows and frames up for the screenshot.
    await sleep(1500)
  }

  // The reduced right-click menu of a text field. The call to show the menu is
  // taken here and not forwarded, so no native menu is left open.
  async function editMenuProbe() {
    var sent = []
    var realSend = window.IPCRenderer.send
    window.IPCRenderer.send = function (channel, payload) {
      if (channel === 'show-context-menu') { sent.push(payload); return }
      return realSend.apply(this, arguments)
    }
    var host = document.createElement('div')
    host.innerHTML = '<input id="pe-text" value="hello"><input id="pe-pass" type="password" value="secret"><textarea id="pe-ro" readonly>ro</textarea><div id="pe-plain">plain</div>'
    document.body.appendChild(host)
    function ask(id, select) {
      var el = document.getElementById(id)
      if (select && el.select) el.select()
      var ev = new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 31, clientY: 42 })
      el.dispatchEvent(ev)
      return { prevented: ev.defaultPrevented, last: sent[sent.length - 1] }
    }
    function roles(r) { return r.last ? r.last.items.map(function (i) { return i.role }).join(',') : '' }
    var a = ask('pe-text', false), b = ask('pe-text', true), c = ask('pe-pass', true), d = ask('pe-ro', true)
    var n = sent.length
    var e = ask('pe-plain', false)
    add('edit-menu.text-field', a.prevented && roles(a) === 'paste,selectAll' && a.last.x === 31 && a.last.y === 42, roles(a))
    add('edit-menu.selection-adds-cut-copy', b.prevented && roles(b) === 'cut,copy,paste,selectAll', roles(b))
    add('edit-menu.password-has-no-cut-copy', c.prevented && roles(c) === 'paste,selectAll', roles(c))
    add('edit-menu.read-only-has-no-cut-paste', d.prevented && roles(d) === 'copy,selectAll', roles(d))
    add('edit-menu.other-elements-no-engine-menu', e.prevented && sent.length === n, 'prevented=' + e.prevented)
    window.IPCRenderer.send = realSend
    host.remove()
  }

  // The update dialog shows the release notes as text.
  function releaseNotesProbe() {
    var box = $('<div>')
    var hostile = '## What changed\n* Fix a <img src=x onerror=window.__pwned=1> bug in https://github.com/x/y\n* Add [link](javascript:alert(1)) support.\n\nPlain **words**'
    renderPlainReleaseNotes(box, hostile)
    var el = box[0]
    add('release-notes.text-only', el.querySelectorAll('img,a,script,iframe').length === 0 && !window.__pwned, el.innerHTML.slice(0, 200))
    add('release-notes.structure', el.querySelectorAll('h6').length === 1 && el.querySelectorAll('li').length === 2 && el.querySelectorAll('p').length === 1, el.innerHTML.slice(0, 200))
    add('release-notes.markup-shown-as-text', el.textContent.indexOf('<img') >= 0, 'the tag stays visible as text')
  }

  // ---- keyboard and accessibility checks ----
  // A script cannot press Tab (a synthetic key does not move the focus), so the
  // order is read from the page: what can take focus, in document order, with a
  // name. What the engines do with a real Tab key, a screen reader or high
  // contrast is for a person to try (docs/go-qa-matrix.md, accessibility rows).
  var FOCUSABLE = 'a[href],button,input:not([type=hidden]),select,textarea,[tabindex],[role=button]'
  function visible(el) {
    var b = el.getBoundingClientRect()
    var st = window.getComputedStyle(el)
    return b.width > 0 && b.height > 0 && st.visibility !== 'hidden' && st.display !== 'none' && !el.closest('[hidden],[aria-hidden=true]')
  }
  function ids(el, attr) {
    return (el.getAttribute(attr) || '').split(/\s+/).filter(Boolean).map(function (id) {
      var t = document.getElementById(id)
      return t ? t.textContent.trim() : ''
    }).join(' ').trim()
  }
  function nameOf(el) {
    var n = (el.getAttribute('aria-label') || '').trim() || ids(el, 'aria-labelledby')
    if (!n && el.labels && el.labels.length) n = Array.prototype.map.call(el.labels, function (l) { return l.textContent.trim() }).join(' ').trim()
    if (!n) n = (el.textContent || '').trim()
    if (!n) { var c = el.querySelector('[aria-label],img[alt]'); n = c ? (c.getAttribute('aria-label') || c.getAttribute('alt') || '').trim() : '' }
    if (!n) n = (el.getAttribute('title') || el.getAttribute('placeholder') || el.getAttribute('data-title') || '').trim()
    if (!n && el.tagName === 'INPUT' && /^(button|submit|reset)$/.test(el.type)) n = (el.value || '').trim()
    return n
  }
  function focusables(root) {
    return Array.prototype.filter.call(root.querySelectorAll(FOCUSABLE), function (el) {
      return !el.disabled && el.getAttribute('tabindex') !== '-1' && visible(el)
    })
  }
  function pathOf(el) {
    return el.tagName.toLowerCase() + (el.id ? '#' + el.id : '') + (el.className && typeof el.className === 'string' ? '.' + el.className.trim().split(/\s+/).slice(0, 2).join('.') : '')
  }
  // What is known to lack a name of its own: the dialogs that have no title.
  var UNTITLED_DIALOGS = ['extraDataActions', 'generalPurposeDialog', 'searchConnections']

  async function a11yProbe() {
    var modals = Array.prototype.slice.call(document.querySelectorAll('div.modal'))
    var unnamed = modals.filter(function (m) {
      return !(m.getAttribute('role') === 'dialog' && m.getAttribute('aria-modal') === 'true' && nameOf(m).length > 0)
    }).map(function (m) { return m.id })
    var unexpected = unnamed.filter(function (id) { return UNTITLED_DIALOGS.indexOf(id) < 0 })
    add('a11y.dialogs-have-role-and-name', modals.length > 10 && unexpected.length === 0, modals.length + ' dialogs, unexpected without a name: ' + unexpected.join(','))
    info('a11y.dialogs-without-name', unnamed.join(','))

    var all = focusables(document.body)
    var positive = all.filter(function (el) { return parseInt(el.getAttribute('tabindex'), 10) > 0 })
    add('a11y.no-positive-tabindex', positive.length === 0, positive.slice(0, 5).map(pathOf).join(' '))
    var nameless = all.filter(function (el) { return nameOf(el).length === 0 })
    info('a11y.controls-without-name', nameless.length + ' of ' + all.length + ': ' + nameless.slice(0, 8).map(pathOf).join(' '))
    var stuck = all.filter(function (el) { el.focus(); return document.activeElement !== el })
    info('a11y.visible-controls-that-refuse-focus', stuck.length + ' of ' + all.length + ': ' + stuck.slice(0, 8).map(pathOf).join(' '))
    if (document.activeElement && document.activeElement.blur) document.activeElement.blur()

    // The dialog of a connection's programs: opened for a connection that has none.
    if (typeof Modules === 'undefined' || !Modules.Connections || !Modules.Connections.openScriptsDialog) { add('a11y.scripts-dialog-opens', false, 'the function is missing'); return }
    var dlg = document.getElementById('connectionScriptsDialog')
    Modules.Connections.openScriptsDialog('probews', 'probeconn', 'Probe connection')
    var shown = await waitFor(function () { return dlg.classList.contains('show') && visible(dlg) }, 10000)
    add('a11y.scripts-dialog-opens', shown, '')
    if (!shown) return
    await waitFor(function () { return dlg.querySelector('span.scripts-state').textContent.length > 0 }, 10000)
    await sleep(500)
    add('a11y.scripts-dialog-focus-moves-inside', dlg.contains(document.activeElement), 'active=' + (document.activeElement ? pathOf(document.activeElement) : 'none'))
    var inside = focusables(dlg)
    add('a11y.scripts-dialog-controls-named', inside.length >= 3 && inside.every(function (el) { return nameOf(el).length > 0 }), inside.map(function (el) { return pathOf(el) + '=' + nameOf(el).slice(0, 20) }).join(' | '))
    var order = inside.map(function (el) { return el.classList.contains('scripts-add') ? 'add-' + el.getAttribute('data-phase') : el.classList.contains('scripts-toggle') ? 'toggle' : el.classList.contains('btn-primary') ? 'close' : '?' })
    add('a11y.scripts-dialog-tab-order', order.join(',') === 'add-pre,add-post,close', order.join(',') + ' (the toggle is disabled with nothing to enable)')
    add('a11y.scripts-dialog-state-is-announced', dlg.querySelector('p[role=status]') !== null && nameOf(dlg.querySelector('p[role=status]')).length > 0, '')
    dlg.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', keyCode: 27, which: 27, bubbles: true }))
    var closed = await waitFor(function () { return !dlg.classList.contains('show') }, 5000)
    add('a11y.scripts-dialog-closes-on-escape', closed, '')
  }

  // ---- main window ----
  async function mainProbe() {
    var diag = window.__ipcDiag
    var shown = false
    // A hidden page's timers are throttled, so wait by the clock.
    var i
    shown = await waitFor(function () { return diag.pushes.indexOf('windows-shown') >= 0 }, 150000)
    info('stage.extra-resources-path', diag.pushes.indexOf('extra-resources-path') >= 0)
    info('stage.utils-loaded', typeof getRandom !== 'undefined' && typeof addLog !== 'undefined')
    info('stage.libs-loaded', typeof I18next !== 'undefined')
    info('stage.windows-shown', shown)
    add('windows-shown-pushed', shown, 'the intro was closed and the main window shown by the renderer handshake')
    var s = size('div.body')
    add('first-paint', shown && nonZero(s) && document.readyState === 'complete', 'div.body=' + JSON.stringify(s) + ' readyState=' + document.readyState)

    var ipc = window.IPCRenderer

    // logging: in the "logging" scenario the renderer has started the session
    // itself through its own addLog, so the probe does not start another.
    var scenario = await call('Scenario')
    // What the page keeps in localStorage (query history, shortcuts, zoom) has
    // to survive a restart: the first run writes, the second reads.
    if (scenario === 'storage-write') {
      localStorage.setItem('probe-persist', 'kept-1')
      Store.set('probe-persist-store', { n: 2 })
      add('storage.written', localStorage.getItem('probe-persist') === 'kept-1' && Store.get('probe-persist-store').n === 2, location.origin)
    }
    if (scenario === 'storage-read') {
      var kept = localStorage.getItem('probe-persist')
      var keptStore = Store.get('probe-persist-store')
      add('storage.persisted-across-restart', kept === 'kept-1' && !!keptStore && keptStore.n === 2, 'localStorage=' + kept + ' store=' + JSON.stringify(keptStore) + ' origin=' + location.origin)
    }
    // Start a session only when none is running: the renderer starts its own
    // when it has logging enabled, and a second start is refused.
    var started = await ipc.invoke('logging:get:info')
    if (scenario !== 'logging' && !(started && started.file)) ipc.send('logging:init', { date: Date.now(), id: 'probe1' })
    ipc.send('logging:add', { date: Date.now(), type: 'info', log: 'probe-log-line' })
    var logInfo = null
    var logEnd = Date.now() + 20000
    while (!(logInfo && logInfo.file) && Date.now() < logEnd) {
      await sleep(100)
      logInfo = await ipc.invoke('logging:get:info')
    }
    add('logging-round-trip', !!logInfo && typeof logInfo.file === 'string' && logInfo.file.length > 0 && logInfo.folder === null, JSON.stringify(logInfo))

    // encrypt then decrypt a metadata blob, through the renderer's own
    // helpers (utils/extensions.js) with IDs made the way the renderer makes them
    var plain = 'probe-secret-text'
    var name = 'metadata_' + getRandom.id()
    encryptTextBG(plain, name)
    var got = null
    var n = 0
    var encEnd = Date.now() + 30000
    while (got !== plain && Date.now() < encEnd) {
      await sleep(200)
      got = await new Promise(function (resolve) {
        decryptTextBG('', resolve, name)
      })
      n++
    }
    add('encrypt-decrypt-round-trip', got === plain, 'attempts=' + n + ' got=' + (got === plain ? 'plaintext' : JSON.stringify(got)))

    // keychain, through the keytar module the renderer uses
    var kt = window.nodeRequire('keytar')
    // A value the renderer can parse: it reads this slot itself.
    var kcValue = '["probe-kc-value"]'
    await kt.setPassword('AxonOpsWorkbenchVarsManifest', 'content', kcValue)
    var kv = await kt.findPassword('AxonOpsWorkbenchVarsManifest')
    var missing = await kt.findPassword('AxonOpsWorkbenchContentProtection')
    add('keychain-round-trip', kv === kcValue && missing === null, 'value=' + kv + ' missing=' + JSON.stringify(missing) + ' typeof=' + typeof missing)
    add('keychain-unknown-service-refused', (await rejects(kt.findPassword('AxonOpsWorkbench'), /invalid payload/)) === 'ok' && consumeCallError(/^keytar:find: .*invalid payload/))

    // the registry's refusals
    add('unknown-channel-refused', (await rejects(ipc.invoke('probe:no-such-channel'), /unknown channel/)) === 'ok' && consumeCallError(/^probe:no-such-channel: .*unknown channel/))
    add('unexpected-payload-refused', (await rejects(ipc.invoke('logging:get:info', { extra: 1 }), /invalid payload/)) === 'ok' && consumeCallError(/^logging:get:info: .*invalid payload/))
    // the Settings folder list: listed by the main process, and no path taken from the page
    var toolLists = await ipc.invoke('settings:tool-paths:get')
    add('tool-paths-listed', Array.isArray(toolLists) && toolLists.length === 2 && toolLists[0].tool === 'docker' && Array.isArray(toolLists[0].folders), JSON.stringify(toolLists))
    add('tool-paths-path-refused', (await rejects(ipc.invoke('settings:tool-paths:add', { tool: 'docker', path: '/usr/bin' }), /invalid payload/)) === 'ok' && consumeCallError(/^settings:tool-paths:add: .*invalid payload/))
    var toolBox = document.querySelector('div.tool-paths')
    add('tool-paths-list-shown', !!toolBox && !toolBox.hidden && !!toolBox.querySelector('button.tool-paths-add'), 'box=' + !!toolBox)
    // choosing the tool in Settings (the app clicks the saved tool's tile when the dialog opens) draws the list from the answer
    $('div.management-tools.settings-dialog div.tool[tool="docker"]').click()
    var listDrawn = await waitFor(function () { return !!document.querySelector('div.tool-paths-list div.empty') }, 20000)
    add('tool-paths-list-drawn', listDrawn, 'an empty list is drawn with its hint')
    ipc.send('cassandra-copyright-acknowledged')
    var refusedIntroOnly = await waitFor(function () { return consumeCallError(/^cassandra-copyright-acknowledged: .*not available to this window/) }, 10000)
    add('intro-only-channel-refused', refusedIntroOnly, '')
    await editMenuProbe()
    releaseNotesProbe()
    await a11yProbe()
    await securityProbe()
    if (scenario === 'webview') await webviewProbe()
    await report()
  }

  log('script started, readyState=' + document.readyState)
  window.addEventListener('DOMContentLoaded', function () {
    log('DOMContentLoaded')
    var run = win === 'intro' ? introProbe : mainProbe
    run().catch(function (e) {
      add('probe-crashed', false, e && e.stack || e)
      report()
    })
  })
})()
