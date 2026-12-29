const fs = require('fs')
const path = require('path')

const root = path.join(__dirname, '..', '..', '..')
// The file is a plain script that defines globals, as the app loads it
const source = fs.readFileSync(path.join(root, 'renderer', 'js', 'utils', 'cql_session.js'), 'utf8')
const { traceView, traceNotices, serialConsistencyCommand } = new Function(`${source}\nreturn { traceView, traceNotices, serialConsistencyCommand }`)()

const answer = (data) => ({ result: { success: true, data }, connectionID: 'c' })

describe('traceView', () => {
  test('a complete trace is shown without a notice', () => {
    expect(traceView(answer({ complete: true, events: [{ activity: 'Parsing' }] }))).toEqual({ shown: true, complete: true, empty: false, noticeKey: '' })
  })

  test('a trace that is still being written is shown as incomplete', () => {
    expect(traceView(answer({ complete: false, events: [{ activity: 'Parsing' }] }))).toEqual({ shown: true, complete: false, empty: false, noticeKey: traceNotices.partial })
  })

  test.each([[[]], [null], [undefined]])('a trace with the events %p says that nothing is written yet', (events) => {
    expect(traceView(answer({ complete: false, events }))).toEqual({ shown: true, complete: false, empty: true, noticeKey: traceNotices.empty })
  })

  test.each([[null], [undefined], [{}], [{ result: { success: false } }], [{ result: { success: true } }]])('the answer %p has nothing to show', (data) => {
    expect(traceView(data).shown).toBe(false)
  })
})

describe('serialConsistencyCommand', () => {
  test('is empty while the level cannot be sent', () => {
    expect(serialConsistencyCommand(false, 'LOCAL_SERIAL', 'SERIAL', '\n')).toBe('')
  })

  test('sets the level when it can be sent', () => {
    expect(serialConsistencyCommand(true, 'LOCAL_SERIAL', 'SERIAL', '\n')).toBe('SERIAL CONSISTENCY LOCAL_SERIAL;\n')
  })

  test('is a comment when the session already has the level', () => {
    expect(serialConsistencyCommand(true, 'SERIAL', 'SERIAL', '\n')).toBe('-- SERIAL CONSISTENCY SERIAL; Note: CQL session already using this CL\n')
  })
})

describe('the page', () => {
  const read = (file) => fs.readFileSync(path.join(root, file), 'utf8')

  test('no dialog writes the command by itself', () => {
    const dir = path.join(root, 'renderer', 'js', 'events', 'connections')

    for (const file of ['ipc-metadata-dialog.js', 'ipc-misc.js'])
      expect(fs.readFileSync(path.join(dir, file), 'utf8')).not.toMatch(/`(-- )?SERIAL CONSISTENCY/)
  })

  test('the file is loaded by the page and by its bundle', () => {
    for (const file of ['renderer/js/init.js', 'tools/bundle/build.mjs'])
      expect(read(file)).toContain("'cql_session'")
  })

  test.each(fs.readdirSync(path.join(root, 'localization')).filter((file) => file.endsWith('.json')))('%s has every text', (file) => {
    const json = JSON.parse(read(`localization/${file}`))
    const translation = json[Object.keys(json).find((key) => typeof json[key] == 'object')].translation

    for (const key of [...Object.values(traceNotices), 'try again'])
      expect(translation[key]).toBeTruthy()
  })
})
