const fs = require('fs')
const path = require('path')

// The Alter UDT dialog, taken from the source as it is. Cassandra accepts ALTER TYPE ... ADD and RENAME only: dropping
// a field is not supported and changing a field's type was removed (CASSANDRA-12443)
const source = fs.readFileSync(path.join(__dirname, '..', '..', '..', 'renderer', 'js', 'events', 'connections', 'ipc-metadata-dialog.js'), 'utf8')
// The statement builder runs from its start to where it hands the statements to the editor
const builderStart = source.indexOf('updateActionStatusForUDTs = () => {')
const builderEnd = source.indexOf('actionEditor.setValue(statements.join(OS.EOL))', builderStart)
const builder = source.slice(builderStart, builderEnd)

describe('the statements of the Alter UDT dialog', () => {
  test('are found in the source', () => {
    expect(builderStart).toBeGreaterThan(-1)
    expect(builderEnd).toBeGreaterThan(builderStart)
  })

  test('never drop a field', () => {
    expect(builder).not.toMatch(/ALTER TYPE \$\{keyspaceName\}\.\$\{udtName\} DROP/)
  })

  test('never change the type of a field', () => {
    expect(builder).not.toMatch(/ALTER TYPE \$\{keyspaceName\}\.\$\{udtName\} ALTER /)
  })

  test('still add and rename fields', () => {
    expect(builder).toMatch(/ALTER TYPE \$\{keyspaceName\}\.\$\{udtName\} ADD /)
    expect(builder).toMatch(/ALTER TYPE \$\{keyspaceName\}\.\$\{udtName\} RENAME /)
  })
})

describe('an existing field of the Alter UDT dialog', () => {
  const match = /lockOriginalUDTField = (\(row\) => setTimeout\([\s\S]*?\n\s*\}\))/.exec(source)

  test('is locked by the dialog', () => {
    expect(match).not.toBeNull()
    expect(source.match(/lockOriginalUDTField\(row\)/g) || []).toHaveLength(2)
  })

  test('can be renamed but not deleted or retyped', () => {
    jest.useFakeTimers()
    const realJQuery = jest.requireActual('jquery')
    const lock = new Function('$', `return ${match[1]}`)(realJQuery)

    document.body.innerHTML = `<div class="row">
        <div class="form-outline"><input class="fieldName"></div>
        <div class="form-outline"><input class="fieldDataType"></div>
        <div class="form-outline"><input class="collectionItemType"></div>
        <div class="form-outline"><input class="collectionKeyType"></div>
        <a action="delete-udt" class="btn"></a>
      </div>`
    const row = realJQuery('div.row')

    lock(row)
    jest.runAllTimers()

    expect(row.find('a[action="delete-udt"]').hasClass('disabled')).toBe(true)
    for (const name of ['fieldDataType', 'collectionItemType', 'collectionKeyType'])
      expect(row.find(`input.${name}`).is(':disabled')).toBe(true)
    expect(row.find('input.fieldName').is(':disabled')).toBe(false)
    jest.useRealTimers()
  })
})
