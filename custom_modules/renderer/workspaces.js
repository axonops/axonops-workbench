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
 * The page has no Node `fs`; the workspaces are read and written by the main
 * process through the `workspaces:*` channels, and a workspace is named by its
 * ID, never by a path.
 */
// Workspaces as last listed; `getWorkspacesNoAsync` answers from it
const workspacesCache = {
  list: []
}

let getWorkspacesIPC = async () => {
  let workspaces = await IPCRenderer.invoke('workspaces:list')

  workspacesCache.list = Array.isArray(workspaces) ? workspaces : []

  return JSON.parse(JSON.stringify(workspacesCache.list))
}

/**
 * Module to handle all workspaces processes in the project
 *
 * Return all saved workspaces
 *
 * @Return: {object} list of saved workspaces
 */
let getWorkspacesInternal = async () => {
  let workspaces = [] // Final object which be returned

  // Add log about this process
  try {
    addLog(`Retrieve saved workspaces`, 'process')
  } catch (e) {}

  try {
    return await getWorkspacesIPC()
  } catch (e) {
    try {
      errorLog(e, 'workspaces')
    } catch (e) {}

    return workspaces
  }
}

let getWorkspaces = async () => await getWorkspacesInternal()

let getWorkspacesNoAsync = () => {
  // Answered from the last listing; it is refreshed by every change
  return JSON.parse(JSON.stringify(workspacesCache.list))
}

/**
 * Save a passed workspace object
 *
 * @Parameters:
 * {object} `workspace` the workspace's object - info and data - to be saved
 *
 * @Return: {boolean} the saving process has succeeded or failed
 */
let saveWorkspace = async (workspace) => {
  // Saving process status: [-2: Duplication in ID, -1: Duplication in name, 0: Not saved, 1: Saved]
  let status = 0

  // Add log about this process
  try {
    addLog(`Save workspace with attributes '${JSON.stringify(workspace)}'`, 'process')
  } catch (e) {}

  /**
   * An import is finished by the main process from the handle it gave when the
   * folder was inspected; the page names no path.
   */
  if (workspace.importHandle != undefined) {
    try {
      status = await IPCRenderer.invoke('workspaces:import', {
        handle: workspace.importHandle,
        id: workspace.id,
        name: workspace.name,
        color: workspace.color,
        connections: Array.isArray(workspace.checkedConnections) ? workspace.checkedConnections : []
      })

      await getWorkspacesIPC()
    } catch (e) {
      try {
        errorLog(e, 'workspaces')
      } catch (e) {}
    }

    return status
  }

  /**
   * A workspace is created by the main process, which derives the folder from
   * the name. In a folder of the user's choosing it is given the grant the
   * folder dialog answered with and keeps the folder itself.
   */
  if ((workspace.defaultPath || typeof workspace.grant == 'string') && workspace.connectionsPath == undefined) {
    try {
      let payload = {
        id: workspace.id,
        name: workspace.name,
        color: workspace.color
      }

      if (!workspace.defaultPath)
        payload.grant = workspace.grant

      status = await IPCRenderer.invoke('workspaces:create', payload)

      await getWorkspacesIPC()
    } catch (e) {
      try {
        errorLog(e, 'workspaces')
      } catch (e) {}
    }

    return status
  }

  return status
}

/**
 * Update a passed workspace
 *
 * @Parameters:
 * {object} `workspace` the workspace's info and data to be saved
 *
 * @Return: {boolean} the updating process has succeeded or failed
 */
let updateWorkspace = async (workspace) => {
  // Updating process status: [false: Not updated, true: Updated]
  let status = false

  // Add log about this process
  try {
    addLog(`Attempt to update/edit workspace with attributes ${JSON.stringify(workspace)}`, 'process')
  } catch (e) {}

  // Moving a workspace to another folder is not available in the Go build
  if (workspace.extra != undefined && typeof workspace.extra.grant == 'string')
    return false

  // The main process finds the workspace by its ID and renames its folder; the location stays
  if (workspace.id != undefined && workspace.extra != undefined && (workspace.extra.defaultPath || workspace.extra.keep)) {
    try {
      status = await IPCRenderer.invoke('workspaces:update', {
        id: workspace.id,
        name: workspace.name,
        color: workspace.color
      }) === true

      await getWorkspacesIPC()
    } catch (e) {
      try {
        errorLog(e, 'workspaces')
      } catch (e) {}
    }

    return status
  }

  return status
}

/**
 * Delete a passed workspace
 *
 * @Parameters:
 * {object} `workspace` the target workspace's object
 * {object} `workspaces` an array of all saved workspaces
 * {boolean} `?keepFiles` whether or not related files should be kept in the system
 *
 * @Return: {boolean} the deletion process's status
 */
let deleteWorkspace = async (workspace, workspaces, keepFiles = false) => {
  // Deletion process status: [false: Not deleted, true: deleted]
  let status = false

  // Add log about this process
  try {
    addLog(`Delete workspace with attributes '${JSON.stringify(workspace)}'`, 'process')
  } catch (e) {}

  if (workspace != undefined && workspace.id != undefined) {
    try {
      status = await IPCRenderer.invoke('workspaces:delete', {
        id: workspace.id,
        keepFiles: keepFiles === true
      }) === true

      await getWorkspacesIPC()
    } catch (e) {
      try {
        errorLog(e, 'workspaces')
      } catch (e) {}
    }

    return status
  }

  return status
}

let ignoredWorkspaces = [],
  watchWorkspacePath = (workspaceID, workspacePath, callback) => {
    if (Modules.Workspaces.ignoredWorkspaces.includes(workspaceID)) {
      Modules.Workspaces.ignoredWorkspaces = Modules.Workspaces.ignoredWorkspaces.filter((id) => id != workspaceID)
      return
    }

    // Clear existing watcher timeout for this workspace
    if (globalTrackers.workspaceWatchers[workspaceID]) {
      clearTimeout(globalTrackers.workspaceWatchers[workspaceID])

      delete globalTrackers.workspaceWatchers[workspaceID]
    }

    // Store the new timeout ID to prevent timer accumulation
    globalTrackers.workspaceWatchers[workspaceID] = setTimeout(async () => {
      let accessible

      // Asked by ID; a failed call is not taken as a missing folder
      try {
        accessible = await IPCRenderer.invoke('workspaces:accessible', {
          id: workspaceID
        })
      } catch (e) {
        accessible = true
      }

      if (!accessible) {
        // Path no longer accessible - clear tracker and call callback
        delete globalTrackers.workspaceWatchers[workspaceID]

        return callback()
      }

      // Path still accessible - schedule next check
      watchWorkspacePath(workspaceID, workspacePath, callback)
    }, getRandom.numberInterval(1000, 10000))
  }

module.exports = {
  getWorkspaces,
  getWorkspacesNoAsync,
  saveWorkspace,
  updateWorkspace,
  deleteWorkspace,
  ignoredWorkspaces,
  watchWorkspacePath
}
