import { spawn, type ChildProcess } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'

// Starts the app once for the whole run and waits until its WebView2 answers
// on the DevTools port. The binary is a -tags dev build: only that build reads
// AXONOPS_WORKBENCH_DEBUG_PORT, AXONOPS_WORKBENCH_ROOT and
// AXONOPS_WORKBENCH_ASSETS. Everything the app writes goes below logs/root,
// which CI uploads with the log when a run fails.
//
// The dev build uses the real OS keychain and the installed app's
// single-instance lock: on a developer's machine, close the app first (a
// second instance exits at once) and expect its Credential Manager entries to
// be shared. CI runners have neither.
//
// env: WORKBENCH_BIN (required), WORKBENCH_DEBUG_PORT (default 9222),
// WORKBENCH_ASSETS (default: the repository, which needs node_modules installed)

const e2eDir = path.resolve(__dirname, '..')
const repo = path.resolve(e2eDir, '..', '..')
const logsDir = path.join(e2eDir, 'logs')

async function cdpReady(endpoint: string): Promise<boolean> {
  try {
    const res = await fetch(`${endpoint}/json/version`)
    return res.ok
  } catch {
    return false
  }
}

function logTail(file: string): string {
  try {
    return fs.readFileSync(file, 'utf8').split('\n').slice(-40).join('\n')
  } catch {
    return '(no log)'
  }
}

export default async function globalSetup(): Promise<() => Promise<void>> {
  const bin = process.env.WORKBENCH_BIN
  if (!bin || !fs.existsSync(bin)) throw new Error(`WORKBENCH_BIN must name a -tags dev build of the app (got ${bin})`)
  const port = process.env.WORKBENCH_DEBUG_PORT || '9222'
  const endpoint = `http://127.0.0.1:${port}`
  if (await cdpReady(endpoint)) throw new Error(`something already answers on ${endpoint}`)

  const root = path.join(logsDir, 'root')
  fs.rmSync(logsDir, { recursive: true, force: true })
  fs.mkdirSync(path.join(root, 'config'), { recursive: true })
  // The shipped config has the licence notice acknowledged, so the intro
  // window hands over to the main window without a click.
  fs.copyFileSync(path.join(repo, 'config', 'app-config.cfg'), path.join(root, 'config', 'app-config.cfg'))

  const logFile = path.join(logsDir, 'workbench.log')
  const out = fs.openSync(logFile, 'a')
  const app: ChildProcess = spawn(bin, [], {
    cwd: root,
    env: {
      ...process.env,
      AXONOPS_WORKBENCH_ROOT: root,
      AXONOPS_WORKBENCH_ASSETS: process.env.WORKBENCH_ASSETS || repo,
      AXONOPS_WORKBENCH_DEBUG_PORT: port
    },
    stdio: ['ignore', out, out]
  })
  let spawnError: Error | undefined
  app.on('error', (err) => (spawnError = err))

  const deadline = Date.now() + 120_000
  try {
    while (!(await cdpReady(endpoint))) {
      if (spawnError) throw new Error(`the app could not be started: ${spawnError.message}`)
      if (app.exitCode !== null) throw new Error(`the app exited with ${app.exitCode} before the DevTools port opened (is another instance running?):\n${logTail(logFile)}`)
      if (Date.now() > deadline) throw new Error(`no DevTools endpoint on ${endpoint} after 120s:\n${logTail(logFile)}`)
      await new Promise((r) => setTimeout(r, 500))
    }
  } catch (err) {
    if (app.exitCode === null) app.kill()
    fs.closeSync(out)
    throw err
  }
  process.env.WORKBENCH_CDP = endpoint

  return async () => {
    if (app.exitCode === null) {
      const exited = new Promise((r) => app.once('exit', r))
      app.kill()
      await Promise.race([exited, new Promise((r) => setTimeout(r, 10_000))])
    }
    fs.closeSync(out)
  }
}
