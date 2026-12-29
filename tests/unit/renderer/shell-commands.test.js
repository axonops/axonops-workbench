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

// The query tracing, session and CQL description search boxes, taken from the source as they are
describe('the search boxes of a work area', () => {
  const toggles = [...source.matchAll(/\$\(this\)\.toggle\((\w+Content)(\..+searchValue\))\)$/gm)]
    .map(([, name, rest]) => ({ name, shows: new Function(name, 'searchValue', `return ${name}${rest}`) }))

  test('are all found', () => {
    expect(toggles.map((toggle) => toggle.name)).toEqual(['queryContent', 'blockContent', 'descriptionContent'])
  })

  test.each(['queryContent', 'blockContent', 'descriptionContent'])('%s: show what matches, wherever it matches', (name) => {
    const { shows } = toggles.find((toggle) => toggle.name == name)

    expect(shows('selectfromusers', 'select')).toBe(true)
    expect(shows('selectfromusers', 'users')).toBe(true)
    expect(shows('selectfromusers', 'insert')).toBe(false)
  })

  test.each(['queryContent', 'blockContent', 'descriptionContent'])('%s: take the text as text, not a pattern', (name) => {
    const { shows } = toggles.find((toggle) => toggle.name == name)

    expect(shows('count(*)', 'count(*)')).toBe(true)
    expect(shows('selectfromusers', '.*')).toBe(false)
  })
})

// The schema tree's context menu, taken from the source as it is
describe('the context menu of a system keyspace', () => {
  const match = /if \(isSystemKeyspace\)\n\s+(.+)$/m.exec(source)

  test('is filtered in the source, and Drop Keyspace is a DDL command there', () => {
    expect(match).not.toBeNull()
    expect(source).toMatch(/action: 'dropKeyspace'/)
    expect(source).toMatch(/commands\.ddl = commands\.ddl\.concat\(\[\{[\s\S]*?action: 'dropKeyspace'/)
  })

  test('offers no Drop Keyspace', () => {
    const filter = new Function('commands', 'contextMenu', `${match[1]}\nreturn { commands, contextMenu }`)

    const drop = { action: 'dropKeyspace' }, alter = { action: 'alterKeyspace' }
    const { commands, contextMenu } = filter({ ddl: [alter, drop] }, [])

    expect(commands.ddl).toEqual([alter])
    expect(contextMenu).toEqual([])
  })
})

// The query tracing table and chart, taken from the source as they are
describe('the query tracing of a statement', () => {
  const events = [
    { source: '10.0.0.1', source_elapsed: 100 },
    { source: '10.0.0.2', source_elapsed: 40 },
    { source: '10.0.0.1', source_elapsed: 350 },
    { source: '10.0.0.2', source_elapsed: 90 }
  ]

  test('gives each row the time since the previous event of the same node', () => {
    const [, expression] = /sourceActivity\.source_elapsed_new = (.+)$/m.exec(source)
    const delta = new Function('sourceActivity', 'result', 'index', `return ${expression}`)

    expect(events.map((event, index) => delta(event, events, index))).toEqual(['0.10ms', '0.04ms', '0.25ms', '0.05ms'])
  })

  test('gives each node its largest elapsed time in the chart', () => {
    const [, expression] = /elapsedTime = (groupedResult\[source\]\.reduce\(.+)$/m.exec(source)
    const elapsedOf = new Function('groupedResult', 'source', 'initTime', `return ${expression}`)
    const groupedResult = { '10.0.0.1': [events[0], events[2]], '10.0.0.2': [events[1], events[3]] }

    expect(elapsedOf(groupedResult, '10.0.0.1', 0)).toBe(350)
    expect(elapsedOf(groupedResult, '10.0.0.2', 0)).toBe(90)
  })
})
