// The modules that custom_modules/main/consts.js loads by computed path. They
// are registered before consts is evaluated (see modules.js).
import { registerModule } from './globals.js'
import * as cqlshrc from '../js/defaults/cqlshrc.js'
import * as dockerCompose from '../js/defaults/docker-compose.js'

registerModule('/renderer/js/defaults/cqlshrc', cqlshrc.default || cqlshrc)
registerModule('/renderer/js/defaults/docker-compose', dockerCompose.default || dockerCompose)
