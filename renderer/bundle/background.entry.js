// Entry of the background-processes page's bundle.
import './runtime.js'
import './modules.js'
import 'bundle:registry'
import { markBundle, runRegistered } from './runtime.js'

markBundle('background')
runRegistered('/renderer/js/background_processes.js')
