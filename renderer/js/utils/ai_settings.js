/**
 * The AI section of the settings dialog
 * The providers come from the main process; what is sent back on save is decided here
 */

/**
 * Build what the save button sends
 *
 * @Parameters:
 * {object} `edits` the fields the user changed, by provider ID: `{model, url, key}`
 * {object[]} `providers` the providers as the main process last answered
 * {string} `chosen` the ID of the chosen provider, empty for none
 *
 * @Return: {object} `keys` the keys to store, `update` the payload of `settings:ai:save`
 */
let aiSaveRequests = (edits, providers, chosen) => {
  let known = Array.isArray(providers) ? providers.filter((provider) => provider != null && typeof provider.id == 'string') : [],
    find = (id) => known.find((provider) => provider.id == id),
    keys = [],
    updates = []

  edits = edits != null && typeof edits == 'object' ? edits : {}

  for (let id of Object.keys(edits)) {
    let provider = find(id),
      edit = edits[id] || {}

    // An edit for a provider the main process did not list is dropped, as it would be refused
    if (provider == undefined)
      continue

    updates.push({
      id,
      model: `${edit.model || ''}`.trim(),
      url: `${edit.url || ''}`.trim()
    })

    let key = `${edit.key || ''}`.trim()

    // An empty field keeps the stored key
    if (key.length > 0 && provider.needsKey)
      keys.push({
        provider: id,
        key
      })
  }

  return {
    keys,
    update: {
      provider: find(chosen) != undefined ? chosen : '',
      providers: updates
    }
  }
}

/**
 * What the AI section shows for the answer of `settings:ai:test`
 *
 * @Parameters:
 * {object} `check` the answer: `{ok, reason, status, message, provider, model}`
 *
 * @Return: {object} `ok`, `key` the mulang key of the text, `detail` the provider's own words, may be empty
 */
let aiCheckView = (check) => {
  if (check == null || typeof check != 'object')
    return {
      ok: false,
      key: 'the provider could not be checked',
      detail: ''
    }

  let detail = typeof check.message == 'string' ? check.message : '',
    status = Number.isInteger(check.status) && check.status > 0 ? `HTTP ${check.status}` : ''

  if (status.length > 0)
    detail = detail.length > 0 ? `${status}: ${detail}` : status

  if (check.ok === true)
    return {
      ok: true,
      key: 'the provider answered; AI queries are ready',
      detail: ''
    }

  let keys = {
    'not-configured': 'choose a provider, and give a key when it needs one',
    'auth': 'the provider refused the API key',
    'model': 'the provider has no such model, or the base URL is wrong',
    'rate': 'the provider is limiting requests or the quota is used up',
    'network': 'the provider could not be reached'
  }

  return {
    ok: false,
    key: keys[check.reason] || 'the provider refused the request',
    detail
  }
}

/**
 * The models the model field offers for what has been typed
 *
 * @Parameters:
 * {string[]} `models` the provider's models, as the main process answered
 * {string} `typed` the model field's content
 *
 * @Return: {string[]} the models that contain the typed text, all of them when the text is empty or is one of them, at most 100
 */
let aiModelOptions = (models, typed) => {
  let known = Array.isArray(models) ? models.filter((model) => typeof model == 'string' && model.length > 0) : [],
    text = `${typed || ''}`.trim().toLowerCase()

  if (text.length > 0 && !known.some((model) => model.toLowerCase() == text))
    known = known.filter((model) => model.toLowerCase().includes(text))

  return known.slice(0, 100)
}
