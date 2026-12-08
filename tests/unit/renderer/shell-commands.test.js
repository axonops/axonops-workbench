const fs = require('fs')
const path = require('path')

const root = path.join(__dirname, '..', '..', '..')
const read = (file) => fs.readFileSync(path.join(root, file), 'utf8')

// The helpers file defines globals, as the app loads it
const { minifyText } = new Function(`${read('renderer/js/utils/crypto.js')}\nreturn { minifyText }`)()

// The checks the session runs on a typed statement before it goes to Go, taken from the source as they are
const source = read('renderer/js/events/connections/events-get-connections.js')
const checkOf = (name) => {
  const match = new RegExp(`let ${name} = (.+)$`, 'm').exec(source)

  if (match == null)
    throw new Error(`${name} is not in the source`)

  return new Function('statement', 'minifyText', `return ${match[1]}`)
}

describe('typed shell commands the renderer handles', () => {
  const isClearCommand = checkOf('isClearCommand')

  // As in cqlsh, the case of a command does not matter
  test.each(['clear', 'CLEAR', 'Clear', 'cls', 'CLS', ' Cls '])('%p clears the console', (statement) => {
    expect(isClearCommand(statement, minifyText)).toBe(true)
  })

  test.each(['SELECT * FROM t', 'CONSISTENCY', 'quit'])('%p does not', (statement) => {
    expect(isClearCommand(statement, minifyText)).toBe(false)
  })
})
