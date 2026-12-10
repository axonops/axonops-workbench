/*
 * © 2024 AxonOps Limited. All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */


/**
 * Click actions that the markup asks for with attributes, in place of inline handler attributes, which a page policy without 'unsafe-inline' refuses
 *
 * data-click-target="<selector>": clicks the element(s) the selector matches; with data-click-delay="<ms>" the click comes after that time
 * data-click-do="<name>": runs the named action below with the element carrying the attribute as `this`
 *
 * The listeners are delegated, so markup made later by the renderer is covered as well
 */
{
  const actions = {
    'toggle-grandparent': function() {
      $(this).parent().parent().toggleClass('show')
    },
    'label': function() {
      handleLabelClickEvent(this)
    },
    'execute-statement': function() {
      executeStatement(this)
    },
    'copy-statement': function() {
      copyStatement(this)
    },
    'go-to-node': function() {
      goToNodeInTree($(this).attr('data-node-name'))
    },
    'toggle-errors': function() {
      $(this).parent().children('div.sub-output-content.all-errors').slideToggle('fast')
      $(this).parent().children('span.arrow').toggleClass('show')
    }
  }

  $(document).on('click', '[data-click-target]', function() {
    let target = $(this).attr('data-click-target'),
      delay = parseInt($(this).attr('data-click-delay'))

    if (isNaN(delay))
      $(document).find(target).click()
    else
      setTimeout(() => $(document).find(target).click(), delay)
  })

  $(document).on('click', '[data-click-do]', function() {
    let action = actions[$(this).attr('data-click-do')]

    if (action != undefined)
      action.call(this)
  })
}
