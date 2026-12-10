// What the renderer's computed require calls resolve to in a bundle. Import
// this before the page's script. Order matters: defaults.js first, because
// consts needs its modules while it is evaluated.
import './defaults.js'
import { registerModule } from './globals.js'
import * as consts from '../../custom_modules/main/consts.js'
import appInfo from 'app-info'

registerModule('/custom_modules/main/consts', consts.default || consts)
registerModule('/package.json', appInfo)
