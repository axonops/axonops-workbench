// Smoke probe page script (probe builds only). Runs first in every page, waits
// for the page to get as far as it can, runs a few real channels end to end
// and reports what it saw to Go. It adds no behaviour to the page.
(function () {
  'use strict'

  var win = /\/intro\.html$/.test(location.pathname) ? 'intro' : 'main'
  var checks = []
  var reported = false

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
    return rt.Call.ByName('main.ProbeService.' + method)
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
    ipc.send('cassandra-copyright-acknowledged')
    var refusedIntroOnly = await waitFor(function () { return consumeCallError(/^cassandra-copyright-acknowledged: .*not available to this window/) }, 10000)
    add('intro-only-channel-refused', refusedIntroOnly, '')
    await securityProbe()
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
