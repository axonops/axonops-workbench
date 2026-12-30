/**
 * The AI query mode of a session's editor
 * A question in plain language goes to the main process, which answers with CQL; the CQL is run
 * through the normal statement path, and only after the user confirms when it may change anything
 */

// Statements that only read; anything else is confirmed before it runs
const AIReadStatements = ['SELECT', 'DESCRIBE', 'DESC', 'LIST', 'SHOW']

const AIMaxOptions = 20

/**
 * Split a CQL text into its statements, without their comments
 * The rules are those of `split.go`: a `;` or a comment mark inside a string, a quoted name or a `$$` body is part of it
 *
 * @Parameters:
 * {string} `cql` the CQL text
 *
 * @Return: {string[]} the statements, or null when a string, a quoted name, a `$$` body or a comment is left open
 */
let aiSplitStatements = (cql) => {
  // In order: line comment (Cassandra ends it at a carriage return too), block comment, string, quoted name, `$$` body, the opening of one that never ends, the rest
  let tokens = cql.match(/(?:--|\/\/)[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:[^']|'')*'|"(?:[^"]|"")*"|\$\$[\s\S]*?\$\$|\/\*|\$\$|[\s\S]/g) || [],
    statements = ['']

  for (let token of tokens) {
    if (['/*', '$$', "'", '"'].includes(token))
      return null

    if (token == ';')
      statements.push('')
    else
      statements[statements.length - 1] += /^(--|\/\/|\/\*)/.test(token) ? ' ' : token
  }

  return statements.map((statement) => statement.trim()).filter((statement) => statement.length > 0)
}

/**
 * Whether every statement of a CQL text only reads
 * A statement that cannot be told apart counts as one that writes
 *
 * @Parameters:
 * {string} `cql` the generated CQL
 *
 * @Return: {boolean} true when nothing in it can change data or schema
 */
let aiStatementIsRead = (cql) => {
  if (typeof cql != 'string')
    return false

  let statements = aiSplitStatements(cql)

  if (statements == null || statements.length <= 0)
    return false

  return statements.every((statement) => AIReadStatements.includes(`${statement.split(/\s+/)[0]}`.toUpperCase()))
}

/**
 * The mulang key of the text shown for a failed question
 *
 * @Parameters:
 * {string} `code` the error code the main process answered with
 *
 * @Return: {string} the key
 */
let aiErrorKey = (code) => {
  switch (code) {
    case 'not-configured':
      return 'no AI provider is set up; choose one in Settings, AI queries'
    case 'unavailable':
      return 'AI queries are not available in this build'
    case 'provider-auth':
      return 'the AI provider refused the API key; check the key in Settings, AI queries'
    case 'provider-model':
      return 'the AI provider has no such model, or the base URL is wrong; check them in Settings, AI queries'
    case 'provider-network':
      return 'the AI provider could not be reached; check the base URL and the network'
    case 'provider-request':
      return 'the AI provider works but refused the request for this question; the provider may not support the tools AI queries use'
    case 'provider-rate':
      return 'the AI provider is limiting requests or the quota is used up; try again later'
    case 'busy':
      return 'the session is busy, try again when the current request ends'
    case 'timeout':
      return 'the AI provider took too long to answer'
    case 'canceled':
      return 'the request was canceled'
    case 'session':
      return 'the session is not connected'
    case 'invalid':
      return 'the question could not be sent; it may be too long'
    default:
      return 'the AI provider could not answer; check the provider, model and key in Settings'
  }
}

let aiStrings = (value, max) => Array.isArray(value) ? value.filter((item) => typeof item == 'string' && item.length > 0).slice(0, max) : []

/**
 * Turn the answer of `cql:ai:ask` or `cql:ai:reply` into what the editor shows
 *
 * @Parameters:
 * {object} `result` the answer of the main process: `{ok, answer}` or `{ok: false, error}`
 *
 * @Return: {object} `state` is one of `error`, `clarify`, `not-relevant`, `cql` or `empty`, with the fields that state needs
 */
let aiAnswerView = (result) => {
  if (result == null || typeof result != 'object' || result.ok !== true)
    return {
      state: 'error',
      errorKey: aiErrorKey(result != null && typeof result == 'object' ? result.error : ''),
      detail: result != null && typeof result == 'object' && typeof result.message == 'string' ? result.message : ''
    }

  let answer = result.answer != null && typeof result.answer == 'object' ? result.answer : {},
    text = (value) => typeof value == 'string' ? value : '',
    conversationID = text(answer.conversationID),
    explanation = text(answer.explanation).trim(),
    warnings = aiStrings(answer.warnings, AIMaxOptions),
    clarification = answer.clarification != null && typeof answer.clarification == 'object' ? answer.clarification : null

  if (clarification != null && text(clarification.question).trim().length > 0)
    return {
      state: 'clarify',
      conversationID,
      question: text(clarification.question).trim(),
      options: aiStrings(clarification.options, AIMaxOptions)
    }

  if (answer.notRelevant === true)
    return {
      state: 'not-relevant',
      conversationID,
      explanation
    }

  let cql = text(answer.cql).trim()

  if (cql.length <= 0)
    return {
      state: 'empty',
      conversationID,
      explanation
    }

  return {
    state: 'cql',
    conversationID,
    cql,
    explanation,
    warnings,
    confirm: answer.mutating === true || !aiStatementIsRead(cql)
  }
}

let aiEscape = (text) => `${text}`.replace(/[&<>"']/g, (character) => ({
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;'
})[character])

/**
 * Ask, or reply in a conversation, and show the answer as a block of the session's output
 *
 * @Parameters:
 * {object} `options` `workarea` the session's work area, `connectionID` the session's ID, `text` the question or reply,
 * `sessionContainer` the session's output, `conversationID` set for a reply, `run` called with CQL to run it in the session,
 * `edit` called with CQL to put it in the editor
 */
let aiQuestion = (options) => {
  let workarea = options.workarea,
    text = `${options.text || ''}`.trim(),
    t = (key) => aiEscape(I18next.capitalizeFirstLetter(I18next.t(key)))

  if (text.length <= 0 || workarea.hasClass('ai-asking'))
    return

  workarea.addClass('ai-asking')

  // The question gets its own block in the session's output, as a statement does
  let blockID = getRandom.id(10)

  addBlock(options.sessionContainer, blockID, `<div class="ai-block" style="padding: 4px 0;"><div class="ai-thinking" style="opacity:.8">${t('thinking')}…</div></div>`, null, true, 'neutral', false)

  let block = options.sessionContainer.find(`div.block[data-id="${blockID}"]`),
    panel = block.find('div.ai-block'),
    markFailure = () => {
      let statement = block.children('div.statement')

      statement.removeClass('neutral').addClass('failure')

      statement.find('span.toast-type img').attr('src', '../assets/lottie/failure.gif')
    }

  block.find('div.statement div.text pre').text('AI')

  let request = options.conversationID ? IPCRenderer.invoke('cql:ai:reply', {
    id: options.connectionID,
    conversationID: options.conversationID,
    reply: text
  }) : IPCRenderer.invoke('cql:ai:ask', {
    id: options.connectionID,
    question: text
  })

  request.catch(() => ({
    ok: false,
    error: 'invalid'
  })).then((result) => {
    workarea.removeClass('ai-asking')

    let view = aiAnswerView(result),
      question = `<div class="ai-question" style="opacity:.7;margin-bottom:6px">${aiEscape(text)}</div>`

    switch (view.state) {
      case 'error': {
        markFailure()

        panel.html(`${question}<div class="ai-error" style="color:var(--mdb-danger)">${t(view.errorKey)}.</div>${view.detail.length > 0 ? `<div class="ai-error-detail" style="opacity:.7;margin-top:4px"><code>${aiEscape(view.detail)}</code></div>` : ''}`)
        break
      }
      case 'clarify': {
        panel.html(`${question}<div class="ai-clarification" style="margin-bottom:6px">${aiEscape(view.question)}</div>
          <div class="ai-options" style="display:flex;flex-wrap:wrap;gap:6px"></div>`)

        let optionsContainer = panel.find('div.ai-options')

        for (let option of view.options)
          optionsContainer.append($(`<button type="button" class="btn btn-sm btn-secondary">${aiEscape(option)}</button>`).click(() => aiQuestion({
            ...options,
            text: option,
            conversationID: view.conversationID
          })))

        // A clarification without choices is answered from the editor
        workarea.data('aiConversationID', view.conversationID)
        break
      }
      case 'not-relevant':
      case 'empty': {
        panel.html(`${question}<div class="ai-explanation">${aiEscape(view.explanation || I18next.t('the question could not be turned into CQL'))}</div>`)
        break
      }
      case 'cql': {
        let warnings = view.warnings.map((warning) => `<li>${aiEscape(warning)}</li>`).join('')

        panel.html(`${question}<div class="ai-explanation" style="margin-bottom:6px">${aiEscape(view.explanation)}</div>
          <pre class="ai-cql" style="white-space:pre-wrap;margin:0 0 6px;padding:6px 8px;border-radius:4px;background:rgba(0,0,0,.25)">${aiEscape(view.cql)}</pre>
          ${warnings.length > 0 ? `<ul class="ai-warnings" style="color:var(--mdb-warning);margin:0 0 6px">${warnings}</ul>` : ''}
          <div class="ai-actions" style="display:flex;gap:6px">
            <button type="button" class="btn btn-sm btn-primary" action="run">${t(view.confirm ? 'review and run' : 'run')}</button>
            <button type="button" class="btn btn-sm btn-secondary" action="edit">${t('edit as CQL')}</button>
          </div>`)

        panel.find('button[action="run"]').click(() => {
          if (!view.confirm)
            return options.run(view.cql)

          openDialog(`${aiEscape(I18next.capitalizeFirstLetter(I18next.t('this statement may change data or schema; run it?')))}<pre style="white-space:pre-wrap;margin-top:8px">${aiEscape(view.cql)}</pre>`, (response) => {
            if (response === true)
              options.run(view.cql)
          })
        })

        panel.find('button[action="edit"]').click(() => options.edit(view.cql))
        break
      }
    }
  })
}
