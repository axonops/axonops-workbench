const fs = require('fs')
const path = require('path')

// The file is a plain script that defines globals, as the app loads it
const source = fs.readFileSync(path.join(__dirname, '..', '..', '..', 'renderer', 'js', 'utils', 'tool_paths.js'), 'utf8')
const { toolPathRows, toolPathAddMessageKey, toolPathsHaveInvalid, toolPathMessages, toolPathAddFailedMessage } = new Function(`${source}\nreturn { toolPathRows, toolPathAddMessageKey, toolPathsHaveInvalid, toolPathMessages, toolPathAddFailedMessage }`)()

const statuses = ['missing', 'not-folder', 'not-accessible', 'relative', 'protected', 'no-tool', 'invalid']

describe('toolPathRows', () => {
  const tools = [
    { tool: 'docker', folders: [{ id: 'a1', path: '/opt/docker/bin', status: 'ok' }, { id: 'b2', path: '/gone', status: 'missing' }] },
    { tool: 'podman', folders: [] }
  ]

  test('lists the folders of the tool asked for, valid ones without a message', () => {
    expect(toolPathRows(tools, 'docker')).toEqual([
      { id: 'a1', path: '/opt/docker/bin', valid: true, messageKey: '' },
      { id: 'b2', path: '/gone', valid: false, messageKey: 'this folder does not exist' }
    ])
    expect(toolPathRows(tools, 'podman')).toEqual([])
  })

  test.each(statuses)('gives a message for the status %s', (status) => {
    const [row] = toolPathRows([{ tool: 'docker', folders: [{ id: 'x', path: '/p', status }] }], 'docker')

    expect(row.valid).toBe(false)
    expect(row.messageKey.length).toBeGreaterThan(0)
  })

  test('treats an unknown status as a folder that cannot be used', () => {
    const [row] = toolPathRows([{ tool: 'docker', folders: [{ id: 'x', path: '/p', status: 'surprise' }] }], 'docker')

    expect(row.valid).toBe(false)
    expect(row.messageKey).toBe('this folder cannot be accessed')
  })

  test.each([undefined, null, {}, 'text', [null], [{ tool: 'docker' }], [{ tool: 'docker', folders: 'x' }], [{ tool: 'other', folders: [] }]])('gives no rows for the answer %p', (answer) => {
    expect(toolPathRows(answer, 'docker')).toEqual([])
  })

  test('drops folders that are not made of an id and a path', () => {
    expect(toolPathRows([{ tool: 'docker', folders: [null, { id: 1, path: '/p' }, { id: 'a' }, { id: 'ok', path: '/p', status: 'ok' }] }], 'docker')).toHaveLength(1)
  })
})

describe('toolPathAddMessageKey', () => {
  test('is empty when the folder was added', () => {
    expect(toolPathAddMessageKey('ok')).toBe('')
  })

  test.each([...statuses, 'duplicate', 'too-many'])('says why %s was refused', (status) => {
    expect(toolPathAddMessageKey(status).length).toBeGreaterThan(0)
  })

  test('has a message for an answer that is not a known status', () => {
    expect(toolPathAddMessageKey('')).toBe('the folder could not be added')
    expect(toolPathAddMessageKey('surprise')).toBe('the folder could not be added')
  })
})

describe('toolPathsHaveInvalid', () => {
  test('is true when any folder is refused', () => {
    expect(toolPathsHaveInvalid([{ valid: true }, { valid: false }])).toBe(true)
    expect(toolPathsHaveInvalid([{ valid: true }])).toBe(false)
    expect(toolPathsHaveInvalid([])).toBe(false)
  })
})

describe('localization of the folder list', () => {
  const keys = [
    ...Object.values(toolPathMessages), toolPathAddFailedMessage,
    'add folder', 'remove folder', 'no extra folders have been added', 'select the folder that contains the containers tool',
    'folders are added and removed at once, without saving the settings', 'the folders could not be read', 'the folder could not be removed'
  ]
  const dir = path.join(__dirname, '..', '..', '..', 'localization')

  test.each(fs.readdirSync(dir).filter((f) => f.endsWith('.json')))('%s has every text', (file) => {
    const json = JSON.parse(fs.readFileSync(path.join(dir, file), 'utf8'))
    const translation = json[Object.keys(json).find((k) => typeof json[k] == 'object')].translation

    for (const key of keys)
      expect(translation[key]).toBeTruthy()
  })
})

