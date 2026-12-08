// Classic script, injected first, so it sees errors thrown by later scripts.
(function () {
  var errors = [];
  var push = function (kind, msg) {
    if (errors.length < 20) errors.push(kind + ': ' + msg);
  };
  window.addEventListener('error', function (e) {
    push('error', (e.message || 'unknown') + (e.filename ? ' @' + e.filename.split('/').slice(-2).join('/') + ':' + e.lineno : ''));
  }, true);
  window.addEventListener('unhandledrejection', function (e) {
    push('rejection', String(e.reason && e.reason.message || e.reason));
  });
  var origError = console.error;
  console.error = function () {
    push('console.error', Array.prototype.slice.call(arguments).join(' ').slice(0, 300));
    return origError.apply(console, arguments);
  };
  window.__spikeErrors = errors;

  // Only the unmodified renderer is auto-reported; the probe page reports itself.
  if (location.pathname.indexOf('/renderer/') !== 0) return;
  window.addEventListener('load', function () {
    setTimeout(async function () {
      var checks = [{
        name: 'renderer.document-loaded',
        status: document.readyState === 'complete' ? 'pass' : 'fail',
        detail: 'readyState=' + document.readyState + ', title=' + document.title
      }, {
        name: 'renderer.node-integration-available',
        status: typeof window.require === 'function' ? 'pass' : 'fail',
        detail: 'typeof require=' + typeof window.require + ', typeof process=' + typeof window.process
      }, {
        name: 'renderer.boots-without-errors',
        status: errors.length === 0 ? 'pass' : 'fail',
        detail: errors.length + ' error(s): ' + errors.slice(0, 6).join(' | ')
      }];
      var rt = await import('/wails/runtime.js');
      await rt.Call.ByName('main.Bridge.Report', JSON.stringify({ page: location.pathname, ua: navigator.userAgent, checks: checks }));
    }, 4000);
  });
})();
