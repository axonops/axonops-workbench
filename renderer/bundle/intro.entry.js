// Entry of the intro page's bundle: the page's own script, unchanged, with the
// Node modules it asks for supplied by the adapters.
import './modules.js'
import '../js/intro.js'

if (window.__ipcDiag) window.__ipcDiag.bundle = 'intro'
