// The invisible Unicode characters in the test inputs (BOM, ZWSP, U+180E, NBSP)
// are deliberate. Do not normalise or strip them.
// Generates diff_golden.json: the input/output pairs of the Electron
// "detect-differentiation" handler (renderer/js/background_processes.js),
// computed by the same code with the real npm diff library.
//
//   NODE_PATH=<dir with node_modules/diff@5.2.x> node diff_gen.js > diff_golden.json
//
// The handler body below is copied from the renderer; only the IPC calls and
// the error log were removed.
const Diff = require('diff')

const detect = (data) => {
  let changedLines = [],
    newLines = []

  try {
    data.oldText = data.oldText.split('\n')
    data.newText = data.newText.split('\n')

    if (data.newText.length <= data.oldText.length)
      throw 0

    let numOfLines = data.newText.length - data.oldText.length

    for (let i = data.newText.length - numOfLines; i < data.newText.length; ++i)
      newLines.push({
        number: i,
        content: data.newText[i],
        type: 'ADD'
      })
  } catch (e) {}

  for (let i = 0; i < data.oldText.length; ++i) {
    try {
      let oldLine = data.oldText[i].replace(/\s+/gm, ''),
        newLine = data.newText[i].replace(/\s+/gm, '')

      let diff = Diff.diffSentences(oldLine, newLine)[0]

      if ([diff.added, diff.removed].some((val) => val != undefined))
        changedLines.push({
          number: i,
          content: oldLine,
          type: 'CHANGE'
        })
    } catch (e) {}
  }

  let result = changedLines.concat(newLines)

  try {
    result = result.map((change) => ({
      ...change,
      content: change.content.trim()
    }))
  } catch (e) {}

  return result
}

const cases = [
  ['', ''],
  ['a', 'a'],
  ['a', 'b'],
  ['a\nb\nc', 'a\nb\nc'],
  ['a\nb\nc', 'a\nX\nc'],
  ['a\nb', 'a\nb\nc\nd'],
  ['a\nb\nc', 'a\nb'],
  ['a\nb\nc', 'x'],
  ['', 'a\nb'],
  ['a\nb', ''],
  ['  key =  value  ', 'key=value'],
  ['key = value', 'key = other'],
  ['a b c', 'abc'],
  ['a\tb', 'a  b'],
  ['one. two.', 'one.two.'],
  ['one. two.', 'one. three.'],
  ['end.', 'end!'],
  ['x', 'x.'],
  ['a\r\nb\r\n', 'a\nb\n'],
  ['a\r\nb', 'a\nB'],
  [' a ', 'a'],
  ['a﻿b', 'ab'],
  ['a\u0085b', 'ab'],
  ['a b', 'ab'],
  ['a​b', 'ab'],
  ['a\v\fb', 'ab'],
  ['a᠎b', 'ab'],
  ['a\nb', 'a\nb\n  padded line  \n\n  '],
  ['a\n\n\nb', 'a\n\n\nB'],
  ['[cql]\nhost = h\nport = 9042', '[cql]\nhost = h\nport = 9043\nssl = true'],
  ['héllo wörld', 'héllo wörld!'],
  ['日本語 テキスト', '日本語テキスト'],
  ['😀 a', '😀a'],
]

console.log(JSON.stringify(cases.map(([o, n]) => ({
  old: o,
  new: n,
  want: detect({ oldText: o, newText: n, requestID: 'x' })
})), null, 1))
