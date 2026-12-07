const fs = require('fs')
const path = require('path')

// The file is a plain script that defines globals, as the app loads it
const source = fs.readFileSync(path.join(__dirname, '..', '..', '..', 'renderer', 'js', 'utils', 'ai_settings.js'), 'utf8')
const { aiSaveRequests, aiCheckView, aiModelOptions } = new Function(`${source}\nreturn { aiSaveRequests, aiCheckView, aiModelOptions }`)()

const providers = [
  { id: 'anthropic', needsKey: true },
  { id: 'ollama', needsKey: false, needsURL: true }
]

describe('aiSaveRequests', () => {
  test('sends the chosen provider and the edited models and URLs, trimmed', () => {
    const { update } = aiSaveRequests({
      ollama: { model: ' llama3:8b ', url: ' http://gpu-box:11434/v1 ', key: '' }
    }, providers, 'ollama')

    expect(update).toEqual({
      provider: 'ollama',
      providers: [{ id: 'ollama', model: 'llama3:8b', url: 'http://gpu-box:11434/v1' }]
    })
  })

  test('stores a typed key, trimmed, for a provider that takes one', () => {
    const { keys } = aiSaveRequests({ anthropic: { model: '', url: '', key: '  sk-ant-1\n' } }, providers, 'anthropic')

    expect(keys).toEqual([{ provider: 'anthropic', key: 'sk-ant-1' }])
  })

  test('keeps the stored key when the field is left empty', () => {
    const { keys } = aiSaveRequests({ anthropic: { model: 'x', url: '', key: '   ' } }, providers, 'anthropic')

    expect(keys).toEqual([])
  })

  test('never sends a key for a provider that takes none', () => {
    const { keys } = aiSaveRequests({ ollama: { key: 'sk-1' } }, providers, 'ollama')

    expect(keys).toEqual([])
  })

  test('drops edits and a choice for providers the main process did not list', () => {
    const { keys, update } = aiSaveRequests({ skynet: { model: 'm', key: 'sk-1' } }, providers, 'skynet')

    expect(keys).toEqual([])
    expect(update).toEqual({ provider: '', providers: [] })
  })

  test('sends an empty provider when none is chosen', () => {
    expect(aiSaveRequests({}, providers, '').update).toEqual({ provider: '', providers: [] })
  })

  test.each([undefined, null, 'text', [null], [{}]])('copes with the providers answer %p', (answer) => {
    expect(aiSaveRequests({ anthropic: { key: 'sk-1' } }, answer, 'anthropic')).toEqual({ keys: [], update: { provider: '', providers: [] } })
  })

  test.each([undefined, null, 'text'])('copes with the edits %p', (edits) => {
    expect(aiSaveRequests(edits, providers, 'anthropic')).toEqual({ keys: [], update: { provider: 'anthropic', providers: [] } })
  })
})

describe('aiCheckView', () => {
  test('a provider that answers is ready', () => {
    expect(aiCheckView({ ok: true, reason: 'ok', status: 200 })).toEqual({ ok: true, key: 'the provider answered; AI queries are ready', detail: '' })
  })

  test('a refused key says so, with the status and the provider\'s words', () => {
    expect(aiCheckView({ ok: false, reason: 'auth', status: 400, message: 'API key not valid' })).toEqual({
      ok: false, key: 'the provider refused the API key', detail: 'HTTP 400: API key not valid'
    })
  })

  test('an unreachable provider has no status', () => {
    expect(aiCheckView({ ok: false, reason: 'network', message: 'dial tcp: connection refused' }).detail).toBe('dial tcp: connection refused')
  })

  test.each([null, 'x', { ok: false, reason: 'new' }])('copes with %p', (check) => {
    expect(aiCheckView(check).ok).toBe(false)
  })
})

describe('aiModelOptions', () => {
  const models = ['gemini-2.5-flash', 'gemini-2.5-pro', 'gemma-3']

  test('everything with nothing typed', () => {
    expect(aiModelOptions(models, '  ')).toEqual(models)
  })

  test('the models containing what is typed, in any case', () => {
    expect(aiModelOptions(models, 'FLASH')).toEqual(['gemini-2.5-flash'])
  })

  test('everything when the field holds one of them, so another can be chosen', () => {
    expect(aiModelOptions(models, 'gemini-2.5-pro')).toEqual(models)
  })

  test('nothing for a model the provider does not list, which stays typed', () => {
    expect(aiModelOptions(models, 'my-fine-tune')).toEqual([])
  })

  test.each([undefined, null, 'x', [null, 7, '']])('copes with the answer %p', (answer) => {
    expect(aiModelOptions(answer, '')).toEqual([])
  })
})
