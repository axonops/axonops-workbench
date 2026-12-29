const fs = require('fs')
const path = require('path')

// The module defines globals and sets `module.exports`, as the app loads it
const source = fs.readFileSync(path.join(__dirname, '..', '..', '..', 'custom_modules', 'renderer', 'shortcuts.js'), 'utf8')
const shortcutsModule = { exports: {} }
new Function('module', source)(shortcutsModule)
const ids = shortcutsModule.exports.getDefaultShortcuts().map((shortcut) => shortcut.id)

describe('the default shortcuts', () => {
  // No basic console exists in 2.0, and no code reads the cell movement entries for the left and above
  test.each(['basic-console-font-increase', 'basic-console-font-decrease', 'basic-console-font-reset', 'next-cell-left', 'next-cell-up'])('do not offer %s, which does nothing', (id) => {
    expect(ids).not.toContain(id)
  })

  test('still offer the others', () => {
    expect(ids).toEqual(expect.arrayContaining(['zoom-in', 'enhanced-console-clear', 'execute-cql-statement', 'next-cell-right', 'next-cell-down']))
  })
})
