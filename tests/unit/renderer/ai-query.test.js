const fs = require('fs')
const path = require('path')

// The file is a plain script that defines globals, as the app loads it
const source = fs.readFileSync(path.join(__dirname, '..', '..', '..', 'renderer', 'js', 'utils', 'ai_query.js'), 'utf8')
const { aiStatementIsRead, aiAnswerView, aiErrorKey, aiEscape } = new Function(`${source}\nreturn { aiStatementIsRead, aiAnswerView, aiErrorKey, aiEscape }`)()

describe('aiStatementIsRead', () => {
  test.each([
    'SELECT * FROM shop.orders LIMIT 10;',
    '  select count(*) from ks.t',
    'DESCRIBE TABLE ks.t',
    'desc keyspaces;',
    'LIST ROLES',
    '-- the orders\nSELECT * FROM t; /* again */ SELECT * FROM u;',
    "SELECT * FROM t WHERE u = 'http://x' AND k = 'a--b';",
    "SELECT * FROM t WHERE u = 'a;b'",
    "SELECT * FROM t WHERE u = 'it''s; DROP'",
    'SELECT "a;b" FROM t // the end',
    "SELECT * FROM t WHERE u = $$ x; -- y $$",
    "-- don't\nSELECT * FROM t"
  ])('reads: %p', (cql) => {
    expect(aiStatementIsRead(cql)).toBe(true)
  })

  test.each([
    'INSERT INTO t (a) VALUES (1)',
    // Cassandra ends a line comment at a carriage return too
    '-- x\rDELETE FROM t WHERE k = 1 /* \nSELECT 1 -- */',
    '// x\rDELETE FROM t WHERE k = 1 /* \nSELECT 1 -- */',
    'UPDATE t SET a = 1 WHERE k = 2',
    'DELETE FROM t WHERE k = 1',
    'TRUNCATE t',
    'DROP TABLE t',
    'CREATE TABLE t (a int PRIMARY KEY)',
    'ALTER TABLE t ADD b int',
    'BEGIN BATCH INSERT INTO t (a) VALUES (1); APPLY BATCH',
    'SELECT * FROM t; DROP TABLE t',
    'GRANT SELECT ON ks TO r',
    '',
    '  ;  ',
    '-- only a comment',
    "SELECT * FROM t WHERE u = 'http://x'; DELETE FROM t WHERE k = 1",
    "SELECT * FROM t WHERE u = 'a--b'; DELETE FROM t WHERE k = 1",
    "SELECT * FROM t WHERE u = '/*'; DELETE FROM t WHERE k = '*/'",
    'SELECT "a--b" FROM t; DELETE FROM t WHERE k = 1',
    'SELECT * FROM t WHERE u = $$--$$; DELETE FROM t WHERE k = 1',
    "SELECT * FROM t WHERE u = 'it''s --'; DELETE FROM t WHERE k = 1",
    "SELECT * FROM t WHERE u = 'open; DELETE FROM t",
    'SELECT * FROM t WHERE u = $$open; DELETE FROM t',
    'SELECT * FROM t /* open',
    null,
    undefined,
    42
  ])('may write: %p', (cql) => {
    expect(aiStatementIsRead(cql)).toBe(false)
  })
})

describe('aiAnswerView', () => {
  test('a read is shown with its explanation and runs without asking', () => {
    expect(aiAnswerView({
      ok: true,
      answer: { conversationID: 'conv-1', cql: ' SELECT * FROM shop.orders LIMIT 10; ', explanation: 'ten orders', mutating: false, warnings: ['no LIMIT given', 7] }
    })).toEqual({
      state: 'cql',
      conversationID: 'conv-1',
      cql: 'SELECT * FROM shop.orders LIMIT 10;',
      explanation: 'ten orders',
      warnings: ['no LIMIT given'],
      confirm: false
    })
  })

  test('a statement the model calls mutating is confirmed', () => {
    expect(aiAnswerView({ ok: true, answer: { cql: 'DELETE FROM t WHERE k = 1', mutating: true } }).confirm).toBe(true)
  })

  test('a write the model calls a read is still confirmed', () => {
    expect(aiAnswerView({ ok: true, answer: { cql: 'TRUNCATE shop.orders', mutating: false } }).confirm).toBe(true)
  })

  test('a clarification offers its options', () => {
    expect(aiAnswerView({
      ok: true,
      answer: { conversationID: 'conv-2', clarification: { question: 'which table?', kind: 'table', options: ['orders', '', null, 'orders_by_day'] } }
    })).toEqual({ state: 'clarify', conversationID: 'conv-2', question: 'which table?', options: ['orders', 'orders_by_day'] })
  })

  test('a question about something else is said so', () => {
    expect(aiAnswerView({ ok: true, answer: { notRelevant: true, explanation: 'not about the database' } }).state).toBe('not-relevant')
  })

  test('an answer without CQL is empty', () => {
    expect(aiAnswerView({ ok: true, answer: { cql: '  ' } }).state).toBe('empty')
  })

  test.each([
    [{ ok: false, error: 'not-configured' }, 'no AI provider is set up; choose one in Settings, AI queries'],
    [{ ok: false, error: 'timeout' }, 'the AI provider took too long to answer'],
    [{ ok: false, error: 'provider-auth' }, 'the AI provider refused the API key; check the key in Settings, AI queries'],
    [{ ok: false, error: 'provider-model' }, aiErrorKey('provider-model')],
    [{ ok: false, error: 'provider' }, aiErrorKey('provider')],
    [{ ok: false, error: 'something new' }, aiErrorKey('provider')],
    [null, aiErrorKey('provider')],
    ['text', aiErrorKey('provider')]
  ])('a failure %p is shown as a text', (result, key) => {
    expect(aiAnswerView(result)).toEqual({ state: 'error', errorKey: key, detail: '' })
  })

  test('a failure carries the provider\'s words', () => {
    expect(aiAnswerView({ ok: false, error: 'provider-auth', message: 'API key not valid' }).detail).toBe('API key not valid')
    expect(aiAnswerView({ ok: false, error: 'provider-auth', message: 7 }).detail).toBe('')
  })
})

describe('aiEscape', () => {
  test('generated text cannot become markup', () => {
    expect(aiEscape(`<img src=x onerror="alert('x')">&`)).toBe('&lt;img src=x onerror=&quot;alert(&#39;x&#39;)&quot;&gt;&amp;')
  })
})
