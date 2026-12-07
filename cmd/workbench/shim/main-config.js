// Stands in for custom_modules/main/config.js in the page. The original read
// and wrote app-config.cfg itself; this asks the config service (through two
// internal channels) and hands back an object with the ConfigParser methods
// the renderer uses. Writes go back as the settings that changed, and the
// service decides which of them are allowed.
(function () {
  'use strict'

  function parserOf(all) {
    var data = JSON.parse(JSON.stringify(all || {}))
    var original = JSON.parse(JSON.stringify(data))
    return {
      get: function (section, key) { return data[section] ? data[section][key] : undefined },
      set: function (section, key, value) { (data[section] = data[section] || {})[key] = String(value) },
      sections: function () { return Object.keys(data) },
      items: function (section) { return Object.assign({}, data[section] || {}) },
      has_section: function (section) { return !!data[section] },
      has_option: function (section, key) { return !!data[section] && key in data[section] },
      _changes: function () {
        var out = []
        Object.keys(data).forEach(function (s) {
          Object.keys(data[s]).forEach(function (k) {
            if (!original[s] || original[s][k] !== data[s][k]) out.push({ section: s, key: k, value: data[s][k] })
          })
        })
        return out
      }
    }
  }

  // Electron read the file synchronously, and the renderer's start-up relies on
  // the callback running before the caller returns. The snapshot is therefore
  // fetched before the page is told it has loaded (see __shimPending in
  // ipc-shim.js) and served from memory; a write updates it at once. Each read
  // also starts one refresh, so a caller that polls (the main window waits for
  // the intro's acknowledgement this way) sees what another window wrote.
  var snapshot
  var writes = 0
  var refreshing = false

  function refresh() {
    if (refreshing) return Promise.resolve()
    refreshing = true
    var seen = writes
    return window.IPCRenderer.invoke('config:get-all').then(
      function (all) { if (seen === writes) snapshot = all },
      function () { if (snapshot === undefined) snapshot = null }
    ).then(function () { refreshing = false })
  }

  var ready = refresh()
  window.__shimPending.push(ready)

  // Same shape as the original: the callback runs once, with null when the
  // configuration cannot be read.
  function getConfig(callback) {
    if (snapshot === undefined) return ready.then(function () { getConfig(callback) })
    callback(snapshot === null ? null : parserOf(snapshot))
    refresh()
  }

  function setConfig(configObject, callback) {
    var changes = configObject && configObject._changes ? configObject._changes() : []
    var done = function () { if (callback) { try { callback() } catch (e) {} } }
    if (!changes.length) return done()
    writes++
    changes.forEach(function (c) { (snapshot[c.section] = snapshot[c.section] || {})[c.key] = c.value })
    window.IPCRenderer.invoke('config:set-many', { settings: changes }).then(done, done)
  }

  // The service owns the file and its migration; there is nothing to merge in
  // the page.
  function mergeConfigFiles(_old, _new, callback) { callback() }

  module.exports = { getConfig: getConfig, setConfig: setConfig, mergeConfigFiles: mergeConfigFiles }
})()
