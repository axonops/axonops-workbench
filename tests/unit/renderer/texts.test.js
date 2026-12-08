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
