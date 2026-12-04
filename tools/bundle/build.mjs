// Builds the renderer's esbuild bundles (#1108): one IIFE per page, written to
// go/cmd/workbench/bundles/ where the Go build embeds them. The renderer's own
// scripts are bundled unchanged; "electron", "path", keytar, node-rsa,
// node-machine-id and os are aliased to the adapters in renderer/bundle/adapters.
// The Electron build does not use any of this: its pages keep their script tags.
//
// usage: node tools/bundle/build.mjs [--node-modules <dir>]
//   --node-modules (or BUNDLE_NODE_MODULES) is the folder esbuild and
//   path-browserify are read from; default: the repository's node_modules.
import { createRequire } from 'node:module'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const args = process.argv.slice(2)
const flag = args.indexOf('--node-modules')
const nodeModules = path.resolve(flag >= 0 ? args[flag + 1] : process.env.BUNDLE_NODE_MODULES || path.join(repo, 'node_modules'))
const out = path.join(repo, 'go', 'cmd', 'workbench', 'bundles')
const adapters = path.join(repo, 'renderer', 'bundle', 'adapters')

let esbuild
try {
  esbuild = createRequire(path.join(nodeModules, 'noop.js'))('esbuild')
} catch (e) {
  console.error(`esbuild not found in ${nodeModules}: run "npm ci --ignore-scripts" in ${repo}`)
  process.exit(1)
}

// One entry per page. Add the next page here.
const entries = { intro: 'renderer/bundle/intro.entry.js' }

const pkg = JSON.parse(fs.readFileSync(path.join(repo, 'package.json'), 'utf8'))

const plugin = {
  name: 'workbench',
  setup(build) {
    // The few fields of package.json the renderer reads, not the whole file.
    build.onResolve({ filter: /^app-info$/ }, () => ({ path: 'app-info', namespace: 'app-info' }))
    build.onLoad({ filter: /.*/, namespace: 'app-info' }, () => ({
      contents: JSON.stringify({ name: pkg.name, title: pkg.title, version: pkg.version, description: pkg.description }),
      loader: 'json'
    }))
    // Node gives each file its own __dirname and __filename. In the page they
    // are the file's place on the source tree's layout, which is how the
    // renderer's computed paths are written. A require whose request is built
    // with Path.join cannot be followed at build time: it goes to
    // bundleRequire (renderer/bundle/globals.js), which knows the few there are.
    build.onLoad({ filter: /\.js$/ }, (args) => {
      const rel = path.relative(repo, args.path)
      const parts = rel.split(path.sep)
      if (rel.startsWith('..') || parts.includes('node_modules') || parts.includes('external')) return null
      let src = fs.readFileSync(args.path, 'utf8')
      const computed = /\brequire\(\s*Path\.join\(/g
      const usesDirname = /\b__dirname\b|\b__filename\b/.test(src)
      if (!usesDirname && !computed.test(src)) return null
      src = src.replace(/\brequire\(\s*Path\.join\(/g, 'bundleRequire(bundlePath.join(')
      const virtual = '/' + parts.join('/')
      const head = usesDirname ? `var __filename=${JSON.stringify(virtual)},__dirname=${JSON.stringify(path.posix.dirname(virtual))};` : ''
      return { contents: head + src, loader: 'js', resolveDir: path.dirname(args.path) }
    })
  }
}

fs.mkdirSync(out, { recursive: true })
for (const f of fs.readdirSync(out)) if (f.endsWith('.js')) fs.rmSync(path.join(out, f))

const result = await esbuild.build({
  absWorkingDir: repo,
  entryPoints: Object.fromEntries(Object.entries(entries).map(([k, v]) => [k, path.join(repo, v)])),
  outdir: out,
  bundle: true,
  format: 'iife',
  platform: 'browser',
  target: ['es2020'],
  legalComments: 'none',
  logLevel: 'info',
  inject: [path.join(repo, 'renderer', 'bundle', 'globals.js')],
  nodePaths: [nodeModules],
  alias: {
    electron: path.join(adapters, 'electron.js'),
    keytar: path.join(adapters, 'keytar.js'),
    'node-rsa': path.join(adapters, 'node-rsa.js'),
    'node-machine-id': path.join(adapters, 'machine-id.js'),
    os: path.join(adapters, 'os.js'),
    path: path.join(nodeModules, 'path-browserify', 'index.js')
  },
  plugins: [plugin]
})
if (result.errors.length) process.exit(1)
