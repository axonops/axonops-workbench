const fs = require('fs')
const path = require('path')

// Texts shown by the renderer that the docs describe: the source uses the key, and every localization file that carries
// the old text carries the new one instead
const root = path.join(__dirname, '..', '..', '..')
const read = (file) => fs.readFileSync(path.join(root, file), 'utf8')
const dir = path.join(root, 'localization')
const files = fs.readdirSync(dir).filter((f) => f.endsWith('.json'))
const translationOf = (file) => {
  const json = JSON.parse(fs.readFileSync(path.join(dir, file), 'utf8'))
  return json[Object.keys(json).find((k) => typeof json[k] == 'object')].translation
}

describe('the warning for cqlsh.rc connection scripts', () => {
  const key = '$data-connection scripts in cqlsh.rc are not run; add the program from the terminal button of the connection card and approve it once'

  test('is the one the renderer shows', () => {
    const source = read('custom_modules/renderer/connections.js')

    expect(source).toContain(`'${key}'`)
    expect(source).not.toContain('are not supported in this build and have been skipped')
  })

  test.each(files)('%s has the text and not the old one', (file) => {
    const translation = translationOf(file)

    expect(translation[key]).toBeTruthy()
    expect(Object.keys(translation).filter((k) => k.includes('are not supported in this build and have been skipped'))).toEqual([])
  })
})

describe('the AI query mode tooltip', () => {
  const key = 'in AI mode the editor takes a question in plain language and answers with CQL. Nothing runs until you click Run; a statement that reads then runs without a confirmation, and one that may change data or schema asks for confirmation first'

  test('is the one the session shows', () => {
    const source = read('renderer/js/events/connections/events-get-connections.js')

    expect(source).toContain(`data-mulang="${key}"`)
    expect(source).not.toContain('A statement that reads runs at once')
  })

  test.each(files)('%s has no old text, and the new one wherever it had the old', (file) => {
    const translation = translationOf(file)

    expect(Object.keys(translation).filter((k) => k.includes('A statement that reads runs at once'))).toEqual([])
    if (file == 'en.json')
      expect(translation[key]).toBeTruthy()
  })
})

describe('the Delete Row/Column menu item', () => {
  test('uses the spelled-out key', () => {
    const source = read('renderer/js/events/connections/events-get-connections.js')

    expect(source).toContain(`I18next.t('delete row/column')`)
    expect(source).not.toContain(`'delete row/colum'`)
  })

  test.each(files)('%s has the label and not the misspelled key', (file) => {
    const translation = translationOf(file)

    expect(translation['delete row/column']).toBeTruthy()
    expect(translation['delete row/colum']).toBeUndefined()
  })
})

describe('the content protection setting', () => {
  // The Go build asks for no OS password when the setting is toggled
  test('has no admin privileges hint', () => {
    expect(read('renderer/views/index.html')).not.toContain('requires admin privileges')
  })
})

describe('the import workspaces dialog', () => {
  // 2.0 always copies an imported workspace into the default location, so the Default Path choice is not shown
  test('hides the Default Path column header', () => {
    expect(read('renderer/views/index.html')).toMatch(/<th [^>]*hidden[^>]*><input [^>]*id="importWorkspacesDefaultPathCheckbox"/)
  })

  test('hides the Default Path cell of each workspace', () => {
    expect(read('renderer/js/events/workspaces.js')).toMatch(/<td [^>]*hidden[^>]*>\s*<input type="checkbox" id="_\$\{importWorkspacesDefaultPathCheckboxInputID\}"/)
  })
})
