/**
 * What a CQL session's work area shows, worked out from the answers of the main process
 */

// The mulang keys of what is said of a trace that is not complete or could not be read
const traceNotices = {
  partial: 'this trace is incomplete; the cluster was still writing it when it was read',
  empty: 'the cluster has not written this trace yet',
  failed: 'the trace could not be read'
}

/**
 * How the answer of `pty:query-tracing` is shown
 *
 * @Parameters:
 * {object} `answer` the answer of the main process, null when the trace could not be read
 *
 * @Return: {object} `shown` is false when there is nothing to show, `complete` is false when more of the trace may come,
 * `empty` is true when it has no events, and `noticeKey` is the mulang key of the notice, empty for a complete trace
 */
let traceView = (answer) => {
  let data = answer?.result?.success === true ? answer.result.data : null

  if (data == null || typeof data != 'object')
    return { shown: false, complete: false, empty: true, noticeKey: '' }

  let complete = data.complete === true,
    empty = !Array.isArray(data.events) || data.events.length <= 0

  return {
    shown: true,
    complete,
    empty,
    noticeKey: complete ? '' : (empty ? traceNotices.empty : traceNotices.partial)
  }
}

/**
 * The line of a generated statement that sets the serial consistency level
 *
 * @Parameters:
 * {boolean} `supported` whether the level can be sent
 * {string} `level` the level to be set
 * {string} `sessionLevel` the level the session already has
 * {string} `eol` the end of the line
 *
 * @Return: {string} the line, commented out when the session has the level, empty when the level can't be sent
 */
let serialConsistencyCommand = (supported, level, sessionLevel, eol) => {
  if (!supported)
    return ''

  let command = `SERIAL CONSISTENCY ${level};`

  return (level == sessionLevel ? `-- ${command} Note: CQL session already using this CL` : command) + eol
}
