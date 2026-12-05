/**
 * The extra folders of the containers tool in the settings dialog (Go build)
 * The list comes from the main process with a status for each folder; what is shown for a status is decided here
 */

// What each status of a folder says, as a localization key. `ok` has no message
const toolPathMessages = {
  'missing': 'this folder does not exist',
  'not-folder': 'this is not a folder',
  'not-accessible': 'this folder cannot be accessed',
  'relative': 'the folder path must be absolute',
  'protected': 'this folder is not allowed, as the app can write to it',
  'no-tool': 'the containers tool was not found in this folder, or it is not executable',
  'invalid': 'the folder path has characters that are not allowed',
  'duplicate': 'this folder is already in the list',
  'too-many': 'too many folders, remove one first'
}

// Shown when a folder could not be added and the reason is not a known status
const toolPathAddFailedMessage = 'the folder could not be added'

/**
 * The rows to draw for one tool
 * Anything unexpected in the answer gives no row, so a bad answer never draws markup from it
 */
const toolPathRows = (tools, tool) => {
  if (!Array.isArray(tools))
    return []

  let entry = tools.find((t) => t != null && t.tool == tool)

  if (entry == null || !Array.isArray(entry.folders))
    return []

  return entry.folders.filter((folder) => folder != null && typeof folder.id == 'string' && typeof folder.path == 'string').map((folder) => ({
    id: folder.id,
    path: folder.path,
    valid: folder.status == 'ok',
    messageKey: folder.status == 'ok' ? '' : (toolPathMessages[folder.status] || toolPathMessages['not-accessible'])
  }))
}

// The message for a refused add; an empty text means the folder was added
const toolPathAddMessageKey = (status) => status == 'ok' ? '' : (toolPathMessages[status] || toolPathAddFailedMessage)

// Whether any folder of the list is refused
const toolPathsHaveInvalid = (rows) => rows.some((row) => !row.valid)
