// The AI section of the settings dialog: the provider used by the AI query mode, the model and base URL of each provider, and each provider's API key
// The API key goes to the system keychain through the main process and is never read back; the page only learns whether one is stored
{
  let section = $(`div.modal#appSettings div.modal-section[section="ai"]`),
    providerInput = section.find('input#aiProvider'),
    modelInput = section.find('input#aiModel'),
    urlInput = section.find('input#aiBaseURL'),
    keyInput = section.find('input#aiAPIKey'),
    providersMenu = section.find(`div.dropdown[for-select="aiProvider"] ul.dropdown-menu`),
    providerDropdown = getElementMDBObject(section.find(`div.dropdown[for-select="aiProvider"]`), 'Dropdown'),
    modelsMenu = section.find(`div.dropdown[for-select="aiModel"] ul.dropdown-menu`),
    modelDropdown = getElementMDBObject(section.find(`div.dropdown[for-select="aiModel"]`), 'Dropdown'),
    modelsStatus = section.find('span[ai-models-status]')

  // The models each provider offers, by provider ID; empty when they could not be listed, so the model is typed
  let aiModels = {},
    modelsRequest = 0

  // The providers as the main process last answered, and the edits not saved yet, by provider ID
  let aiProviders = [],
    aiEdits = {}

  let findAIProvider = (id) => aiProviders.find((provider) => provider.id == id)

  // Keep the shown provider's fields in `aiEdits` before another provider is shown
  let keepAIEdits = () => {
    let id = providerInput.attr('hidden-value')

    if (findAIProvider(id) == undefined)
      return

    aiEdits[id] = {
      model: `${modelInput.val()}`.trim(),
      url: `${urlInput.val()}`.trim(),
      key: `${keyInput.val()}`
    }
  }

  let showAIProvider = (id) => {
    let provider = findAIProvider(id),
      edits = aiEdits[id] || {}

    section.find('div.for-ai-provider').attr('hidden', provider == undefined ? '' : null)

    providerInput.val(provider == undefined ? I18next.capitalize(I18next.t('none')) : provider.name).attr('hidden-value', provider == undefined ? '' : provider.id)

    if (provider == undefined)
      return

    modelInput.val(edits.model != undefined ? edits.model : provider.model)
    urlInput.val(edits.url != undefined ? edits.url : provider.url)
    keyInput.val(edits.key || '')

    section.find('code[ai-default="model"]').text(provider.defaultModel || '-')
    section.find('code[ai-default="url"]').text(provider.defaultURL || '-')

    section.find('div.for-ai-key').attr('hidden', provider.needsKey ? null : '')
    section.find('span[ai-key-status="stored"]').attr('hidden', provider.keyStored ? null : '')
    section.find('span[ai-key-status="none"]').attr('hidden', provider.keyStored ? '' : null)
    section.find('button#aiRemoveAPIKey').attr('hidden', provider.keyStored ? null : '')

    setTimeout(() => [modelInput, urlInput, keyInput].forEach((input) => getElementMDBObject(input).update()))

    loadAIModels(provider)
  }

  let renderAIModelsMenu = () => {
    let id = providerInput.attr('hidden-value'),
      options = aiModelOptions(aiModels[id], modelInput.val())

    modelsMenu.children().remove()

    options.forEach((model) => {
      let element = $(`<li><a class="dropdown-item" href="#"></a></li>`)

      element.children('a').text(model).click(function(e) {
        e.preventDefault()

        modelInput.val(model).trigger('input')

        getElementMDBObject(modelInput).update()

        modelDropdown.hide()
      })

      modelsMenu.append(element)
    })

    return options.length
  }

  // Ask the provider for its models; when that is not possible the model is typed
  let loadAIModels = (provider) => {
    let request = ++modelsRequest,
      arrow = modelInput.parent().children('ion-icon'),
      status = (key, detail = '') => modelsStatus.text(key.length > 0 ? ` · ${I18next.capitalizeFirstLetter(I18next.t(key))}${detail.length > 0 ? `: ${detail}` : ''}` : '')

    aiModels[provider.id] = []

    arrow.attr('hidden', '')

    modelsMenu.children().remove()

    if (provider.needsKey && !provider.keyStored)
      return status('save a key to choose from the provider\'s models')

    status('listing the provider\'s models')

    IPCRenderer.invoke('settings:ai:models', {
      provider: provider.id,
      url: `${urlInput.val()}`.trim()
    }).then((answer) => {
      // A newer request, or another provider, has taken over
      if (request != modelsRequest || providerInput.attr('hidden-value') != provider.id)
        return

      let models = answer != null && Array.isArray(answer.models) ? answer.models : []

      aiModels[provider.id] = models

      if (models.length <= 0)
        return status('the models could not be listed; type the model', answer != null && typeof answer.message == 'string' ? answer.message : '')

      arrow.attr('hidden', null)

      renderAIModelsMenu()

      status(`choose a model or type one`)
    }).catch((e) => {
      if (request == modelsRequest)
        status('the models could not be listed; type the model')

      try {
        errorLog(e, 'settings')
      } catch (e) {}
    })
  }

  modelInput.on('focus', () => {
    if (renderAIModelsMenu() > 0)
      modelDropdown.show()
  }).on('input', () => {
    if (!modelInput.is(':focus'))
      return

    if (renderAIModelsMenu() > 0)
      modelDropdown.show()
    else
      modelDropdown.hide()
  }).on('focusout', () => setTimeout(() => modelDropdown.hide(), 150))

  // A typed base URL may list other models
  {
    let urlTimeout

    urlInput.on('input', () => {
      clearTimeout(urlTimeout)

      urlTimeout = setTimeout(() => {
        let provider = findAIProvider(providerInput.attr('hidden-value'))

        if (provider != undefined)
          loadAIModels(provider)
      }, 800)
    })
  }

  let renderAIProvidersMenu = () => {
    providersMenu.children().remove()

    let options = [{
      id: '',
      name: I18next.capitalize(I18next.t('none'))
    }].concat(aiProviders)

    options.forEach((option) => {
      let element = $(`<li><a class="dropdown-item" href="#"></a></li>`)

      element.children('a').text(option.name).attr('hidden-value', option.id).click(function() {
        keepAIEdits()

        showAIProvider($(this).attr('hidden-value'))
      })

      providersMenu.append(element)
    })
  }

  providerInput.on('focus', () => providerDropdown.show()).on('focusout', () => setTimeout(() => providerDropdown.hide(), 100))

  // Called when the settings dialog is opened
  var loadAISettings = () => {
    aiEdits = {}

    IPCRenderer.invoke('settings:ai:get').then((settings) => {
      aiProviders = settings.providers || []

      renderAIProvidersMenu()

      showAIProvider(settings.provider)
    }).catch((e) => {
      try {
        errorLog(e, 'settings')
      } catch (e) {}
    })
  }

  // Called by the settings' save button; resolves to `true` when everything has been saved
  var saveAISettings = async () => {
    keepAIEdits()

    let requests = aiSaveRequests(aiEdits, aiProviders, providerInput.attr('hidden-value') || '')

    try {
      // Keys first, so a refused key leaves the rest unsaved, as the user sees it
      for (let request of requests.keys) {
        await IPCRenderer.invoke('settings:ai:key:set', request)

        aiEdits[request.provider].key = ''
      }

      let settings = await IPCRenderer.invoke('settings:ai:save', requests.update)

      aiProviders = settings.providers || []
      aiEdits = {}

      showAIProvider(settings.provider)

      return true
    } catch (e) {
      try {
        errorLog(e, 'settings')
      } catch (e) {}

      // A refused value is the payload error; anything else is the keychain or the config file
      let refused = `${e && e.message ? e.message : e}`.includes('invalid payload')

      showToast(I18next.capitalize(I18next.t('AI settings could not be saved')), `${I18next.capitalizeFirstLetter(I18next.t(refused ? 'a model, URL or key was refused; check the values and try again' : 'the keychain or the configuration file could not be written; see the log for the cause'))}.`, 'failure')

      return false
    }
  }

  section.find('button#aiTestProvider').click(async function() {
    let button = $(this),
      result = section.find('div#aiTestResult'),
      escape = (text) => `${text}`.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`)

    button.attr('disabled', '')

    result.attr('hidden', null).css('color', '').text(`${I18next.capitalizeFirstLetter(I18next.t('checking the provider'))}…`)

    try {
      if (!(await saveAISettings()))
        return result.attr('hidden', '')

      let view = aiCheckView(await IPCRenderer.invoke('settings:ai:test'))

      result.css('color', view.ok ? 'var(--mdb-success)' : 'var(--mdb-danger)')
        .html(`${escape(I18next.capitalizeFirstLetter(I18next.t(view.key)))}.${view.detail.length > 0 ? `<br><code>${escape(view.detail)}</code>` : ''}`)
    } catch (e) {
      try {
        errorLog(e, 'settings')
      } catch (e) {}

      result.css('color', 'var(--mdb-danger)').text(`${I18next.capitalizeFirstLetter(I18next.t('the provider could not be checked'))}.`)
    } finally {
      button.attr('disabled', null)
    }
  })

  section.find('button#aiRemoveAPIKey').click(function() {
    let id = providerInput.attr('hidden-value')

    if (findAIProvider(id) == undefined)
      return

    IPCRenderer.invoke('settings:ai:key:delete', {
      provider: id
    }).then(() => {
      findAIProvider(id).keyStored = false

      keepAIEdits()

      if (aiEdits[id] != undefined)
        aiEdits[id].key = ''

      showAIProvider(id)

      showToast(I18next.capitalize(I18next.t('AI queries')), `${I18next.capitalizeFirstLetter(I18next.t('the stored key has been removed'))}.`, 'success')
    }).catch((e) => {
      try {
        errorLog(e, 'settings')
      } catch (e) {}
    })
  })
}
