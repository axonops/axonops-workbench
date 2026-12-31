/**
 * Edit the HTML of a tree node's text before the node is created
 *
 * @Parameters:
 * {string} `html` the node's text
 * {string} `?deleteActionClass` the class of the actions' group - `for-insertion` or `for-deletion` -
 * Passing it adds the delete item button, in the existing actions' group or in a new one
 *
 * @Return: {string} the node's text with the ignorance checkbox hidden
 */
let prepareTreeNodeHTML = (html, deleteActionClass = null) => {
  // `DOMParser` would turn a missing text into the word `undefined`
  if (typeof html != 'string')
    throw new TypeError('The text of a tree node should be a string')

  let body = new DOMParser().parseFromString(html, 'text/html').body

  body.querySelectorAll('div.input-group-text.for-not-ignoring').forEach((element) => element.setAttribute('hidden', ''))

  if (deleteActionClass == null)
    return body.innerHTML

  let deleteItemBtn = `
    <button type="button" class="btn btn-light btn-rounded btn-sm" data-mdb-ripple-color="dark" action="delete-item">
      <ion-icon name="trash-outline"></ion-icon>
      <span mulang="delete item"></span>
    </button>`,
    actionsGroups = body.querySelectorAll('div.input-group-text.for-actions')

  if (actionsGroups.length != 0) {
    actionsGroups.forEach((group) => group.querySelectorAll('button').forEach((button) => button.insertAdjacentHTML('beforebegin', deleteItemBtn)))
  } else {
    body.querySelectorAll('div.input-group').forEach((group) => group.insertAdjacentHTML('beforeend', `
      <div class="input-group-text ${deleteActionClass} for-actions ignored-applied">
        <span class="actions">
          <span mulang="actions" capitalize></span>
          <ion-icon name="right-arrow-filled"></ion-icon>
        </span>
        ${deleteItemBtn}
      </div>`))
  }

  return body.innerHTML
}
