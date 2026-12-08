// Entry of the main window's bundle: the page's scripts, unchanged, in the
// order the page loads them. What the build embeds is described in
// tools/bundle/build.mjs; init.js is evaluated here in place of its script
// tag and loads the rest through loadScript, which the loader answers.
import './runtime.js'
import './modules.js'
// The main process's configuration module is replaced by the shim's adapter
// over the config service; it has to be there before the page reports it has
// loaded (see __shimPending in ipc-shim.js).
import '../../go/cmd/workbench/shim/main-config.js'
import 'bundle:registry'
import { bundleRequire } from './globals.js'
import { installLoader, markBundle, runRegistered } from './runtime.js'

markBundle('main')
installLoader(bundleRequire('jquery'))
runRegistered('/renderer/js/init.js')
