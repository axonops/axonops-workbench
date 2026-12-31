const fs = require('fs')
const path = require('path')

// The file is a plain script that defines a global, as the app loads it
const source = fs.readFileSync(path.join(__dirname, '..', '..', '..', 'renderer', 'js', 'utils', 'tree_node_html.js'), 'utf8')
const prepareTreeNodeHTML = new Function(`${source}\nreturn prepareTreeNodeHTML`)()

const parse = (html) => {
  const container = document.createElement('div')
  container.innerHTML = html
  return container
}

const checkbox = '<div class="input-group-text for-not-ignoring"><div class="circle"></div></div>'
const type = '<div class="input-group-text for-type"><span class="type-value">map&lt;text, int&gt;</span></div>'
const actions = '<div class="input-group-text for-insertion for-actions"><button action="add-item"></button><button action="clear"></button></div>'
const node = (...parts) => `<div class="input-group">${parts.join('')}</div>`

describe('prepareTreeNodeHTML', () => {
  test('hides the ignorance checkbox and changes nothing else', () => {
    expect(prepareTreeNodeHTML(node(checkbox, type))).toBe(node(checkbox.replace('for-not-ignoring"', 'for-not-ignoring" hidden=""'), type))
  })

  test('keeps a checkbox that is hidden already', () => {
    const hidden = checkbox.replace('for-not-ignoring"', 'for-not-ignoring" hidden=""')

    expect(prepareTreeNodeHTML(node(hidden))).toBe(node(hidden))
  })

  test('keeps escaped text escaped', () => {
    expect(prepareTreeNodeHTML(node(type))).toContain('map&lt;text, int&gt;')
  })

  test.each(['for-insertion', 'for-deletion'])('adds an actions group with the class %s when there is none', (name) => {
    const group = parse(prepareTreeNodeHTML(node(checkbox, type), name)).querySelector('.input-group')

    expect(group.lastElementChild.className).toBe(`input-group-text ${name} for-actions ignored-applied`)
    expect(group.querySelectorAll('button[action="delete-item"]')).toHaveLength(1)
    expect(group.querySelector('.for-not-ignoring').hasAttribute('hidden')).toBe(true)
  })

  test('adds the delete button before each button of an existing actions group', () => {
    const result = parse(prepareTreeNodeHTML(node(type, actions), 'for-deletion'))

    expect(result.querySelectorAll('.for-actions')).toHaveLength(1)
    expect([...result.querySelectorAll('button')].map((button) => button.getAttribute('action'))).toEqual(['delete-item', 'add-item', 'delete-item', 'clear'])
  })

  test('returns text without a group as it is', () => {
    expect(prepareTreeNodeHTML('plain', 'for-insertion')).toBe('plain')
    expect(prepareTreeNodeHTML('')).toBe('')
  })

  test.each([undefined, null, 5, {}])('refuses %p, so that the caller keeps the node as it was', (value) => {
    expect(() => prepareTreeNodeHTML(value)).toThrow(TypeError)
  })
})
