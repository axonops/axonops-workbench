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
 * Module to handle CQL snippets feature's processes and actions
 */

/**
 * A snippet never shows a path: a snippet's "path" is `go-snippet:<place>/<file name>` where the place is `global` or a workspace ID
 */
const goSnippetPrefix = 'go-snippet:'

let goSnippetRef = (path) => {
  let value = `${path || ''}`

  if (!value.startsWith(goSnippetPrefix))
    return null

  let rest = value.slice(goSnippetPrefix.length),
    slash = rest.indexOf('/')

  return slash < 0 ? {
    where: rest,
    name: ''
  } : {
    where: rest.slice(0, slash),
    name: rest.slice(slash + 1)
  }
}

let goSnippetsIn = async (where) => {
  let snippets = []

  // Local clusters have no workspace folder, so they have no snippets
  if (!where || where == 'workspace-sandbox')
    return snippets

  try {
    for (let item of (await IPCRenderer.invoke('snippets:list', {
        where
      }))) {
      try {
        if (!FrontMatter.test(item.text))
          continue

        let parsed = FrontMatter(item.text)

        snippets.push({
          attributes: parsed.attributes,
          content: parsed.body,
          path: `${goSnippetPrefix}${where}/${item.name}`,
          creationTimestamp: new Date(parsed.attributes.created_date).getTime()
        })
      } catch (e) {}
    }
  } catch (e) {}

  return snippets
}

let isNotAssociated = (snippet) => typeof snippet.attributes.associated_with != 'object' || (snippet.attributes.associated_with || []).length <= 0

let getSnippetsGo = async (scope, onlyPath) => {
  let workspaces = Modules.Workspaces.getWorkspacesNoAsync()

  if (scope[0] == 'orphaned') {
    let known = []

    for (let workspace of workspaces) {
      try {
        for (let connection of (await Modules.Connections.getConnections(workspace.id)))
          known.push(connection.info.id)
      } catch (e) {}
    }

    let all = [...(await goSnippetsIn('global'))]

    for (let workspace of workspaces)
      all.push(...(await goSnippetsIn(workspace.id)))

    return all.filter((snippet) => !isNotAssociated(snippet) && !known.includes(snippet.attributes.associated_with[0]))
  }

  // Global snippets are those of no workspace, or of `workspaces`
  if (scope.length == 0 || scope[0] == 'workspaces') {
    if (onlyPath)
      return `${goSnippetPrefix}global`

    let snippets = await goSnippetsIn('global')

    if (scope.length >= 1)
      return snippets

    for (let workspace of workspaces)
      snippets.push(...(await goSnippetsIn(workspace.id)))

    return snippets
  }

  if (onlyPath)
    return `${goSnippetPrefix}${scope[0]}`

  let snippets = await goSnippetsIn(scope[0])

  if (scope.length == 1)
    return snippets.filter(isNotAssociated)

  // Deeper scopes: connection, keyspace, table. A snippet belongs to the level it is associated with exactly.
  return snippets.filter((snippet) => {
    let associated = snippet.attributes.associated_with || []

    return associated.length == scope.length - 1 && scope.slice(1).every((item, index) => associated[index] == item)
  })
}

/**
 * `scope` here is an array with maximum 4 items
 * Each item here is a level:
 * Item `0`: `workspaces` or a workspace ID
 * Item `1`: A connection ID
 * Item `2`: A keyspace name in the connection
 * Item `3`: A table name in the keyspace
 * Based on the `length` of the `scope` the workbench will decide from where snippets will be fetched
 * If the scope is nothing (empty array), the workbench will attempt to get all snippets in the data folder
 */
let getSnippets = async (scope = [], onlyPath = false) => {
  // Snippets are kept in the main process's own store, named by place and file name
  return await getSnippetsGo(scope, onlyPath)
}

let deleteSnippet = async (snippetPath) => {
  let isDeleted = false

  try {
    let ref = goSnippetRef(snippetPath)

    if (ref != null)
      isDeleted = (await IPCRenderer.invoke('snippets:delete', ref)) === true
  } catch (e) {}

  return isDeleted
}

let createSnippet = async (snippetMetadata, snippetContent, snippetFolderPath) => {
  let result = {
      isCreated: false,
      snippet: null,
      fileName: `${Sanitize(snippetMetadata.title).replace(/\s+/g, '-')}-${getRandom.id(4)}.cql`
    },
    snippetFileContent = ''

  try {
    snippetFileContent = `${convertJSONObjectToYAML(snippetMetadata)}${snippetContent}`
  } catch (e) {}

  try {
    let ref = goSnippetRef(snippetFolderPath)

    if (ref == null || !FrontMatter.test(snippetFileContent))
      return result

    let created = await IPCRenderer.invoke('snippets:create', {
      where: ref.where,
      title: `${snippetMetadata.title || ''}`.slice(0, 100),
      text: snippetFileContent
    })

    result.fileName = created.name
    result.path = `${goSnippetPrefix}${ref.where}/${created.name}`
    result.isCreated = true
    result.snippet = FrontMatter(snippetFileContent)
  } catch (e) {}

  return result
}

let updateSnippet = async (snippetData) => {
  // Get the attributes and convert it to yaml
  let result = {
      isUpdated: false
    },
    snippetFileContent = ''

  try {
    snippetFileContent = `${convertJSONObjectToYAML(snippetData.attributes)}${snippetData.content}`
  } catch (e) {}

  try {
    let ref = goSnippetRef(snippetData.path)

    if (ref != null && FrontMatter.test(snippetFileContent))
      result.isUpdated = (await IPCRenderer.invoke('snippets:update', {
        where: ref.where,
        name: ref.name,
        text: snippetFileContent
      })) === true
  } catch (e) {}

  return result
}

let buildTreeView = async (specificScope = null) => {
  let extraIconsPath = normalizePath(Path.join(__dirname, '..', '..', 'renderer', 'js', 'external', 'jstree', 'theme', 'extra')),
    [
      workspacesParentID,
      orphanedSnippetsParentID
    ] = getRandom.id(10, 2).map((id) => `_${id}`),
    createSnippetsCounter = async (snippetsScope) => {
        try {
          let snippetsCount = await Modules.Snippets.getSnippets(snippetsScope),
            hashedScope = await MD5(JSON.stringify(snippetsScope))

          snippetsCount = snippetsCount.length

          return `<span class="snippets-counter ${snippetsCount >= 1 ? 'show' : ''}" data-hashed-scope="${hashedScope}"><ion-icon name="snippets"></ion-icon><counter>${snippetsCount}</counter></span>`
        } catch (e) {}
      },
      treeStructure = {
        'types': {
          'default': {
            'icon': normalizePath(Path.join(__dirname, '..', '..', 'renderer', 'assets', 'images', 'tree-icons', 'default.png'))
          }
        },
        'dnd': {
          'is_draggable': false,
          'check_while_dragging': false
        },
        'core': {
          'strings': {
            'Loading ...': ' '
          },
          'themes': {
            'responsive': true,
            'name': 'default-dark'
          },
          'multiple': false,
          'data': [{
              'id': workspacesParentID,
              'parent': '#',
              'text': `Workspaces`,
              'type': 'default',
              'icon': normalizePath(Path.join(extraIconsPath, 'workspaces.png')),
              'state': {
                'opened': specificScope != null,
                'selected': false
              },
              'a_attr': {
                'allow-right-context': 'false',
                'object-id': 'workspaces',
                'type': 'workspace'
              }
            },
            {
              'id': orphanedSnippetsParentID,
              'parent': '#',
              'text': `Orphaned Snippets`,
              'type': 'default',
              'icon': normalizePath(Path.join(extraIconsPath, 'unlinked.png')),
              'state': {
                'opened': false,
                'selected': false
              },
              'a_attr': {
                'allow-right-context': 'false',
                'object-id': 'orphaned',
                'type': 'orphaned'
              }
            }
          ]
        },
        'plugins': ['types', 'contextmenu', 'search'],
        'contextmenu': {
          'select_node': false
        }
      }

  let workspaces = Modules.Workspaces.getWorkspacesNoAsync(),
    treeConnectionsInfo = []

  sortItemsAlphabetically(workspaces, 'name')

  try {
    if (specificScope != null)
      workspaces = workspaces.filter((workspace) => workspace.id == specificScope.workspaceID)
  } catch (e) {}

  for (let workspace of workspaces) {
    let workspaceNodeID = `_${getRandom.id()}`,
      workspaceStructure = {
        'id': workspaceNodeID,
        'parent': workspacesParentID,
        'text': `${StripTags(workspace.name)}<div class="processing"></div>`,
        'type': 'default',
        'icon': normalizePath(Path.join(extraIconsPath, 'workspace.png')),
        'state': {
          'opened': specificScope != null,
          'selected': false
        },
        'a_attr': {
          'allow-right-context': 'false',
          'object-id': `${workspace.id}`,
          'object-name': `${workspace.name}`,
          'type': 'workspace'
        }
      }

    treeStructure.core.data.push(workspaceStructure)

    let workspaceConnections = await Modules.Connections.getConnections(workspace.id)

    sortItemsAlphabetically(workspaceConnections, 'name')

    try {
      if (specificScope != null)
        workspaceConnections = workspaceConnections.filter((connection) => connection.info.id == specificScope.connectionID)
    } catch (e) {}

    for (let connection of workspaceConnections) {
      let connectionNodeID = `_${getRandom.id()}`,
        connectionStructure = {
          'id': connectionNodeID,
          'parent': workspaceNodeID,
          'text': `${StripTags(connection.name)}<div class="processing"></div>`,
          'type': 'default',
          'icon': normalizePath(Path.join(extraIconsPath, 'connection.png')),
          'state': {
            'opened': specificScope != null,
            'selected': false
          },
          'a_attr': {
            'allow-right-context': 'false',
            'workspace-id': `${workspace.id}`,
            'workspace-name': `${workspace.name}`,
            'object-id': `${connection.info.id}`,
            'object-name': `${connection.name}`,
            'type': 'connection'
          }
        }

      treeConnectionsInfo.push({
        connectionID: connection.info.id,
        connectionName: connection.name,
        workspaceID: workspace.id,
        workspaceName: workspace.name,
        workspaceNodeID: workspaceNodeID,
        nodeID: connectionNodeID
      })

      treeStructure.core.data.push(connectionStructure)
    }
  }

  return {
    treeStructure,
    treeConnectionsInfo,
    workspacesParentID
  }
}

let loadConnectionMetadata = async (workspaceID, workspaceName, connectionID, connectionName, nodeID, treeObjectID, internalData = null, onlyMetadata = false) => {
  let handleMetadata = (metadata) => {
    let newNodes = [],
      extraIconsPath = normalizePath(Path.join(__dirname, '..', '..', 'renderer', 'js', 'external', 'jstree', 'theme', 'extra'))

    if (treeObjectID != cqlSnippets.treeObjectID)
      return

    try {
      let keyspaces = internalData != null ? metadata : JSON.parse(metadata)

      sortItemsAlphabetically(keyspaces, 'name')

      for (let keyspace of keyspaces) {
        let keyspaceNodeID = `_${getRandom.id()}`,
          keyspaceStructure = {
            'id': keyspaceNodeID,
            'parent': nodeID,
            'text': `${StripTags(keyspace.name)}<div class="processing"></div>`,
            'type': 'default',
            'icon': normalizePath(Path.join(extraIconsPath, 'keyspace.png')),
            'state': {
              'opened': internalData != null && internalData.keyspaceName == keyspace.name,
              'selected': false
            },
            'a_attr': {
              'allow-right-context': 'false',
              'workspace-id': `${workspaceID}`,
              'workspace-name': `${workspaceName}`,
              'connection-id': `${connectionID}`,
              'connection-name': `${connectionName}`,
              'object-id': `${keyspace.name}`,
              'type': 'keyspace'
            }
          }

        newNodes.push(keyspaceStructure)

        for (let table of keyspace.tables) {
          let tableNodeID = `_${getRandom.id()}`,
            tableStructure = {
              'id': tableNodeID,
              'parent': keyspaceNodeID,
              'text': `${StripTags(table)}<div class="processing"></div>`,
              'type': 'default',
              'icon': normalizePath(Path.join(extraIconsPath, 'table.png')),
              'state': {
                'opened': internalData != null && internalData.tableName == table,
                'selected': false
              },
              'a_attr': {
                'allow-right-context': 'false',
                'object-id': `${table}`,
                'workspace-id': `${workspaceID}`,
                'workspace-name': `${workspaceName}`,
                'connection-id': `${connectionID}`,
                'connection-name': `${connectionName}`,
                'keyspace-id': `${keyspace.name}`,
                'type': 'table'
              }
            }

          newNodes.push(tableStructure)
        }
      }

      let jstreeViewObject = $('#cqlSnippets').find('div.side.objects-treeview').find('div.snippets-objects-treeview').jstree(true)

      jstreeViewObject.settings.core.data.push(...newNodes)

      jstreeViewObject.refresh(true)
    } catch (e) {}

    // Always clean up the spinner, regardless of success or failure
    cqlSnippets.finishedLoadingMetadataNodes.push(cqlSnippets.loadingMetadataNodes.find((loadingNode) => loadingNode.nodeID == nodeID))

    cqlSnippets.loadingMetadataNodes = cqlSnippets.loadingMetadataNodes.filter((loadingNode) => loadingNode.nodeID != nodeID)
  }

  if (internalData != null)
    return handleMetadata(internalData.metadata)

  decryptTextBG('', (metadata) => handleMetadata(metadata), `metadata_${connectionID}`)
}

let getConnectionSavedMetadata = async (connectionID, callback) => decryptTextBG('', (metadata) => callback(metadata), `metadata_${connectionID}`)

module.exports = {
  buildTreeView,
  loadConnectionMetadata,
  getSnippets,
  getConnectionSavedMetadata,
  createSnippet,
  updateSnippet,
  deleteSnippet
}
