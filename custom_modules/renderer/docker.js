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
 * Module to handle the Docker - sandbox - feature
 */

/**
 * Set the default docker compose binary to be used
 * Will be updated with Podman tool if needed
 */
let dockerComposeBinary = 'docker compose'

/**
 * The page has no Node `fs` nor shell; local clusters are handled by the main
 * process through the `docker:*` channels, and a project is named by its folder
 * ID, never by a path.
 */
const createdFolders = new Set(), // Folders of the projects created in this window, whose saving the main process has already done
  escapeOutput = (text) => `${text}`.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;'),
  // What a failed call tells the user: the message of the error is a fixed text of the main process
  failureText = (e) => `<pre>${escapeOutput((e && e.message) || e)}</pre>`,
  portText = (port) => port > 0 ? `${port}` : null

/**
 * The Docker compose class with different attributes and methods
 * With each docker container an instance from this class is created
 */
class DockerCompose {
  /**
   * The constructor accepts a folder name for the container
   * In this way, we can start and stop the already created docker project without the need to create a new one
   */
  constructor(folderName = null) {
    /**
     * Set the instance's folder name
     * It can be given, or it'll be random - in case of creating a new container -
     */
    this.folderName = folderName || getRandom.id(5)

    /**
     * Set the docker container name
     * It's the same as the final chosen name for the container's folder
     */
    this.containerName = this.folderName
  }

  /**
   * Create a Docker compose YAML file
   *
   * Cassandra's version can be chosen, values are [3.11, 4.0 (default)]
   */
  async createDockerComposeYAML(cassandraVersion = '4.0', installAxonOps = true, numOfNodes = 3, name = '') {
    // The main process makes the folder ID, the ports and the compose file, and saves the project
    try {
      addLog(`Create local cluster with Cassandra v${cassandraVersion} and ${numOfNodes} node(s)`, 'process')
    } catch (e) {}

    let project = await IPCRenderer.invoke('docker:create', {
      name: name || '',
      cassandraVersion: `${cassandraVersion}`,
      nodes: numOfNodes,
      installAxonOps: !!installAxonOps
    })

    this.folderName = this.containerName = project.folder

    createdFolders.add(project.folder)

    return {
      ...project,
      ports: {
        axonops: portText(project.ports.axonops),
        cassandra: portText(project.ports.cassandra)
      }
    }
  }

  // Apply Cassandra node ID to a given content
  applyCassandraNodeID(content, ID) {
    // Convert the given JSON content from object to a string
    content = JSON.stringify(content)

    // Set the given ID in the suitable positions
    content = content.replace(/\-1/gm, `-${ID}`)

    // Convert the JSON object after the manipulation process to a string
    content = JSON.parse(content)

    // Return final content
    return content
  }

  /**
   * Start/Up a docker container using `docker compose`
   *
   * A callback function should be passed, it'll receive a boolean value based on the success of the process
   * The name of the container can be passed, if it hasn't then the instance's container's name will be used
   */
  async startDockerCompose(pinnedToastID, callback, containerName = null) {
    // Set the container's name, or use the instance's one
    containerName = containerName || this.containerName

    // Add log about this process
    try {
      addLog(`Start local cluster in folder '${this.folderName}' under name 'cassandra_${containerName}'`, 'process')
    } catch (e) {}

    // The main process migrates an old compose file itself and runs the command with no shell
    try {
      if (pinnedToastID != undefined)
        pinnedToast.update(pinnedToastID, '++Starting the containers, this can take a while.')
    } catch (e) {}

    let feedback

    try {
      let result = await IPCRenderer.invoke('docker:start', {
        folder: this.folderName
      })

      feedback = {
        status: result.ok,
        error: result.ok ? '' : `<pre>${escapeOutput(result.output)}</pre>`
      }
    } catch (e) {
      feedback = {
        status: false,
        error: failureText(e)
      }
    }

    try {
      if (pinnedToastID != undefined)
        pinnedToast.update(pinnedToastID, ...(feedback.status ? ['++Waiting for Cassandra to be up and ready.'] : [true, true]))
    } catch (e) {}

    callback(feedback)
  }

  /**
   * Stop/Down a docker container using `docker compose`
   *
   * A callback function should be passed, it'll receive a boolean value based on the success of the process
   */
  stopDockerCompose(pinnedToastID, callback) {
    IPCRenderer.invoke('docker:stop', {
      folder: this.folderName
    }).then((result) => ({
      status: result.ok,
      error: result.ok ? '' : escapeOutput(result.output)
    })).catch((e) => ({
      status: false,
      error: escapeOutput((e && e.message) || e)
    })).then((feedback) => {
      try {
        if (pinnedToastID != undefined)
          pinnedToast.update(pinnedToastID, true, true)
      } catch (e) {}

      callback(feedback)
    })
  }
}

/**
 * Check if the host machine has `docker compose` installed, and - on Linux - if the current user is in the `docker` group
 * Works on all major operating systems (Linux, macOS, and Windows)
 *
 * @Parameters:
 * {object} `callback` function that will be triggered with passing the final result
 *
 * @Return: {boolean} the host machine has `docker compose` and the user is in the docker group or not
 */
let checkDockerCompose = (callback) => {
  // The main process runs the probes and reads the groups of the process
  return Modules.Config.getConfig(async (config) => {
    let selectedManagementTool = config.get('features', 'containersManagementTool'),
      result = {
        installed: false,
        groupOk: true
      }

    try {
      result = await IPCRenderer.invoke('docker:check')

      dockerComposeBinary = `${result.tool == 'podman' ? 'podman' : 'docker'} compose`
    } catch (e) {
      try {
        errorLog(e, 'local clusters')
      } catch (e) {}
    }

    callback(result.installed, result.groupOk, selectedManagementTool)
  })
}

/**
 * Get the set Docker compose binary
 *
 * @Return: {string} the set docker compose binary `docker compose`
 */
let getDockerComposeBinary = () => dockerComposeBinary

/**
 * Check if Cassandra is up and ready to be connected with in the container
 *
 * @Parameters:
 * {integer} `pinnedToastID` the toast ID which its content will be updated
 * {integer} `port` the port in the host machine that connects to Cassandra in the container
 * {object} `callback` function that will be triggered with passing the final result
 *
 * Other parameters are for internal use only
 * `?timestamp` to track how much time elapsed for the entire process
 * `?requestID` helps with keeping the request ID with every new call of the function
 * `?send` helps with not sending the result again if it has already been sent
 *
 * @Return: {boolean}
 */
let checkCassandraInContainer = (pinnedToastID, port, callback, timestamp = null, requestID = null, send = true, isTerminated = false) => {
  if (isTerminated)
    return

  // Define the checking process' different timeout values
  const TimeOut = {
    // Maximum timeout - when it's exceeded the process will be terminated with failure -
    maximum: 360000, // 6 minutes
    // The timeout before executing the process again
    retry: 5000 // 5 seconds
  }

  // Add log about this process
  try {
    addLog(`Check Cassandra is ready to be connected with or not, listen to port '${port}'`, 'process')
  } catch (e) {}

  // If the result has already been sent then skip the upcoming code and break the recursive loop
  if (!send)
    return

  // Manipulate the requestID in a way it won't be `null` whatsoever
  requestID = requestID || getRandom.id(10)

  // Same thing to the timestamp, it won't be `null` at all
  timestamp = timestamp || new Date().getTime()

  // If about 2 minutes have passed and there's no result regards Cassandra then return a `false` result
  if (new Date().getTime() - timestamp >= TimeOut.maximum) {
    // Be sure to not send the result again
    send = false

    return callback({
      connected: false
    })
  }

  // Send test request to the main thread and pass the port and the request's ID
  IPCRenderer.send('pty:test-connection', {
    host: '127.0.0.1',
    port: parseInt(port),
    requestID,
    processID: getRandom.id(20)
  })

  // Once a response from the main thread has been received
  IPCRenderer.on(`pty:test-connection:${requestID}`, (_, result) => {
    // Handle when the process is meant to be terminated
    try {
      // If the result doesn't have `terminated` attribute with `true` then skip this try-catch block
      if (!result.terminated)
        throw 0

      // Close the associated pinned toast
      pinnedToast.update(pinnedToastID, true, true)

      // Call the callback function
      callback(result)

      // The result has been sent
      send = true

      // Skip the upcoming code
      return
    } catch (e) {}

    // If the result has already been sent then skip the upcoming code
    if (!send)
      return pinnedToast.update(pinnedToastID, true, true)

    // If the received result tells that Cassandra is ready then call the callback function and finish the process
    if (result.connected && result.version != undefined) {
      // Add log about the final result of the process
      try {
        addLog(`Cassandra on port '${port}' is ready to be connected with`)
      } catch (e) {}

      // Call the callback function
      callback(result)

      // Skip the upcoming code
      return
    }

    // Make sure to remove all previous listeners to the result from the main thread
    IPCRenderer.removeAllListeners(`pty:test-connection:${requestID}`)

    // Call the update function telling that Cassandra isn't ready yet
    let message = `Cassandra is not ready yet, recheck again in ${TimeOut.retry/1000} seconds`

    pinnedToast.update(pinnedToastID, `++${message}.`)

    try {
      addLog(`${message}. Listen to port '${port}'`)
    } catch (e) {}

    // If the process is meant to be terminated then skip the upcoming code
    if (result.terminated)
      return

    /**
     * Call the function again in a recursive loop
     * Calling it after defined seconds is to give the main thread enough time to terminate the PTY instance and get rid of artifacts
     */
    setTimeout(() => checkCassandraInContainer(pinnedToastID, port, callback, timestamp, requestID, send, result.terminated || isTerminated), TimeOut.retry)
  })
}


/**
 * Check if a given docker/sandbox project is running/being terminated
 *
 * @Parameters:
 * {string} `folderName` the name of the container's folder - parent folder is `docker` by default -
 * {object} `callback` function that will be triggered with passing the final result
 *
 * @Return: {boolean} whether or not the project is running
 */
let checkProjectIsRunning = (folderName, callback) => {
  return IPCRenderer.invoke('docker:is-running', {
    folder: folderName
  }).then((running) => callback(running === true), () => callback(false))
}

/**
 * Get ports (AxonOps agent and Apache Cassandra) from a docker-compose YAML file
 *
 * @Parameters:
 * {string} `folderName` the name of the container's folder - parent folder is `docker` by default -
 *
 * @Return: {object} AxonOps agent and Apache Cassandra ports in the passed YAML file
 */
let getPortsFromYAMLFile = async (folderName) => {
  try {
    let ports = await IPCRenderer.invoke('docker:ports', {
      folder: folderName
    })

    return {
      axonops: portText(ports.axonops),
      cassandra: portText(ports.cassandra)
    }
  } catch (e) {
    try {
      errorLog(e, 'local clusters')
    } catch (e) {}

    return {
      axonops: null,
      cassandra: null
    }
  }
}

/**
 * Get a Docker class instance by passing the project's UI element
 *
 * @Parameters:
 * {object} `connectionElement` the project/connection UI element
 *
 * @Return: {object} the Docker class instance
 */
let getDockerInstance = (connectionElement) => {
  // Get the project's folder name
  let folderName = typeof connectionElement === 'string' ? connectionElement : (getAttributes(connectionElement, 'data-folder') || getAttributes(connectionElement, 'data-id'))

  // Return a Docker class instance with passing the folder name
  return new DockerCompose(folderName)
}

/**
 * Return all saved docker projects
 *
 * @Return: {object} list of saved docker projects
 */
let getProjects = async () => {
  let projects = [] // Final object which be returned

  // Add log about this process
  try {
    addLog(`Retrieve saved local clusters`, 'process')
  } catch (e) {}

  try {
    let listed = await IPCRenderer.invoke('docker:projects')

    return Array.isArray(listed) ? listed.map((project) => ({
      ...project,
      ports: {
        axonops: portText(project.ports.axonops),
        cassandra: portText(project.ports.cassandra)
      }
    })) : projects
  } catch (e) {
    try {
      errorLog(e, 'local clusters')
    } catch (e) {}

    return projects
  }
}

/**
 * Save a passed docker project
 *
 * @Parameters:
 * {object} `project` the project's info and data to be saved
 *
 * @Return: {boolean} the saving process has succeeded or failed
 */
let saveProject = async (project) => {
  // A project made through the main process is saved by it; nothing else can be saved from the page
  return project != undefined && createdFolders.has(project.folder) ? 1 : 0
}

/**
 * Delete a passed docker project
 *
 * @Parameters:
 * {string} `folderName` the name of the project's folder
 * {boolean} `?keepFiles` whether or not related files should be kept in the system
 *
 * @Return: {boolean} the deletion process has succeeded or failed
 */
let deleteProject = async (folderName, keepFiles = false) => {
  try {
    await IPCRenderer.invoke('docker:delete', {
      folder: folderName,
      keepFiles: !!keepFiles
    })

    return true
  } catch (e) {
    try {
      errorLog(e, 'local clusters')
    } catch (e) {}

    return false
  }
}

module.exports = {
  DockerCompose,
  checkDockerCompose,
  checkCassandraInContainer,
  checkProjectIsRunning,
  getPortsFromYAMLFile,
  getDockerInstance,
  getDockerComposeBinary,
  getProjects,
  saveProject,
  deleteProject
}
