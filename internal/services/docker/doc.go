// Package docker runs the local clusters ("sandbox" projects) of the app, as
// the Electron renderer did with docker compose: a project is a folder in the
// localclusters root with a docker-compose.yml, started with
// `<tool> compose -p cassandra_<folder> up -d` and stopped with `down`, where
// <tool> is docker, or podman when the config says so. The CLI is driven, not
// the engine socket, as before.
//
// Manager does the work for Go code. Service is the only type meant to be
// bound to the webview: Check, Projects, Create, Ports, IsRunning, Start,
// Stop, Cancel and Delete. A project is named by its folder ID, never by a
// path. The compose file lives in the localclusters root of the files
// service, which Manager reaches through the Files interface (so symlinks
// and escapes are refused there); the only path Manager hands to a process is
// the working directory of that folder.
//
// Processes. There is no shell. The executable is found by absolute path in
// the folders of the config (containersManagementToolsPaths), then PATH, then
// the usual install places. A folder (or file) that is, or resolves through
// links to, a place inside any folder of the files service is never used,
// compared without regard to case on Windows and macOS: the webview can write
// files there, so it could otherwise plant a docker.exe and have it run. The
// config service refuses such folders when they are set (the shell wires
// that with InsideRoots), and this package checks again each time it looks
// for the tool, which is what counts. The process gets an allow-listed
// environment (the engine socket, credential helpers, home; the ssh agent
// socket only when DOCKER_HOST is ssh://, not for podman's CONTAINER_HOST),
// not the app's. Its PATH is the folder of the tool followed by the system
// PATH (absolute entries outside the files roots), not the folders searched.
// Probes run in the folder of the tool, project commands in the project
// folder. Output of stdout and stderr is capped and cleaned: escape
// sequences, C0 and C1 controls and bidirectional overrides are removed and
// the localclusters path is replaced by a placeholder. A start has a long
// limit, as it pulls images, a stop and the probes shorter ones; one
// operation runs per project, and a stop takes over a running start. Starts
// and deletes share MaxConcurrent slots (over it is ErrBusy); stops have
// MaxStops slots of their own and a stop over that waits for one, until its
// context, Cancel or Shutdown ends it. Cancel, the caller's context, a
// timeout and Shutdown kill the whole process tree (process group on Unix,
// job object on Windows).
//
// Shutdown takes down the projects this process started (or tried to start)
// or saw with containers through IsRunning, with bounded parallelism and
// time, and a project it stopped is left out. Electron stopped every saved
// project; that would let a second copy of the app, or one that exits early,
// stop clusters in use elsewhere. The shell also enables single instance and
// makes the Manager last, just before the app runs. Containers left by an
// earlier run that was killed are not taken down unless the webview asked
// IsRunning about them.
//
// Behaviour kept from the Electron app. A start counts as done when the
// output says a port or name "is already in use". A project's compose file is
// migrated on start when it is an old one that set the AxonOps server with a
// sed command (a backup docker-compose.yml.bak.<yyyymmddhh> is kept).
//
// Changed on purpose. IsRunning asks the selected tool instead of always
// docker, and matches the compose project label exactly instead of a substring
// of the whole listing. The docker group check reads the process's groups
// instead of parsing `groups`. Folder IDs, versions, names and node counts are
// validated here, not trusted from the renderer. The version given to Create is
// the image tag of every Cassandra node (the Electron template hard-coded 5.0
// and ignored it), so it must be one the create dialog offers: 4.0, 4.1 or 5.0,
// the tags of the AxonOps Cassandra image. The AxonOps dashboard host port is a
// free port picked per project, like the Cassandra ports, and the ports of a
// project are distinct (they are not checked against other saved projects,
// which hold no port while stopped); the Electron app gave every project 33787,
// as the template's port placeholders never matched, so a second project with
// AxonOps could not start. Ports are read back from the compose file, so
// projects made before keep 33787. Leaving AxonOps out removes opensearch and
// its volume as well as axon-dash and axon-server; the Electron code removed a
// service called "elasticsearch" that the template does not have, so opensearch
// stayed. Delete refuses a project that has containers (ErrRunning; stop it
// first) where Electron removed the folder and left them running; it writes the
// list first and removes the folder after, so a cancelled delete cannot leave a
// listed project without its compose file. A tool that is missing or cannot run
// does not block a delete; a probe that times out does. The ports in the
// generated compose file are published on 127.0.0.1 only (Electron published
// them on every interface); files of projects made before this are not
// rewritten. The migration of old compose files puts the server address after
// the last item of an existing environment block and reads it from the sed
// replacement text.
//
// The generated compose file is a local sandbox and says so: it turns off
// the OpenSearch security plugin (DISABLE_SECURITY_PLUGIN=true) and sets
// AXON_AGENT_TLS_MODE=none for the agent. Nothing in it is meant for a
// shared or reachable host, which is also why its ports stay on the loopback
// address.
//
// Differences in output. The Electron app streamed the output of `up` into a
// toast every 300 ms and trimmed error text per platform; Start returns the
// cleaned, capped output once the command ends. The project file is passed to
// the tool with -f, so a docker-compose.override.yml next to it is no longer
// merged. Shutdown can hold the app's exit for up to ShutdownTimeout.
//
// Not here. Waiting for Cassandra to accept connections after a start was a
// pty:test-connection call, not Docker; it belongs to the cqlai service. The
// limit.sandbox cap on running projects is checked by the renderer.
//
// Known gap, tracked for before release: Start runs the compose file as it
// is stored. The webview can write docker-compose.yml through the files
// service, so a start runs compose content the webview controls (bind mounts
// of host folders, privileged containers, other images). The file is as
// trusted as the webview. Checking it against the generated template, or
// pinning what Start runs, is not done yet.
package docker
