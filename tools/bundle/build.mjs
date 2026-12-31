// Builds the renderer's esbuild bundles (#1108): one IIFE per page, written to
// cmd/workbench/bundles/ where the Go build embeds them. The renderer's own
// files are used unchanged; "electron", "path", keytar, node-rsa,
// node-machine-id and os are aliased to the adapters in renderer/bundle/adapters,
// and the Node modules a page cannot have are replaced by stand-ins
// (renderer/bundle/adapters/stubs.js).
//
// The intro page is one script. The main window is
// made of script-tag files that share globals (init.js, utils, libs, globs,
// events, vendor scripts): those are not bundled as modules but embedded as
// text, and evaluated in the global scope by renderer/bundle/runtime.js in the
// order the page's own loader asks for them. The CommonJS modules they load
// (custom_modules/renderer, packages) are bundled and resolved by name from a
// registry. The Electron build does not use any of this: its pages keep their
// script tags.
//
// usage: node tools/bundle/build.mjs [--node-modules <dir>]
//   --node-modules (or BUNDLE_NODE_MODULES) is the folder esbuild and
//   path-browserify are read from; default: the repository's node_modules.
//
// The npm packages that end up in the bundles are listed, one folder per line,
// in dist/bundle-packages.txt (BUNDLE_PACKAGES overrides the path), for the
// third-party notices of a release (tools/notices).
import { createRequire } from 'node:module'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { releaseVersion } from './version.mjs'

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const args = process.argv.slice(2)
const flag = args.indexOf('--node-modules')
const nodeModules = path.resolve(flag >= 0 ? args[flag + 1] : process.env.BUNDLE_NODE_MODULES || path.join(repo, 'node_modules'))
const out = path.join(repo, 'cmd', 'workbench', 'bundles')
const adapters = path.join(repo, 'renderer', 'bundle', 'adapters')

let esbuild
try {
  esbuild = createRequire(path.join(nodeModules, 'noop.js'))('esbuild')
} catch (e) {
  console.error(`esbuild not found in ${nodeModules}: run "npm ci --ignore-scripts" in ${repo}`)
  process.exit(1)
}

// One entry per page. Add the next page here.
// A file of the source tree by its place on the page's layout; the packages
// are read from the node_modules folder given (it may live elsewhere).
const abs = (rel) => (rel.startsWith('node_modules/') ? path.join(nodeModules, rel.slice('node_modules/'.length)) : path.join(repo, rel))
const read = (rel) => fs.readFileSync(abs(rel), 'utf8')
const exists = (rel) => fs.existsSync(abs(rel))

function filesIn(rel, { recursive = false, ext = '.js' } = {}) {
  const out = []
  for (const e of fs.readdirSync(path.join(repo, rel), { withFileTypes: true }).sort((a, b) => (a.name < b.name ? -1 : 1))) {
    if (e.name.startsWith('.')) continue
    const child = `${rel}/${e.name}`
    if (e.isDirectory()) {
      if (recursive) out.push(...filesIn(child, { recursive, ext }))
    } else if (e.name.endsWith(ext)) out.push(child)
  }
  return out
}

// Scripts the page evaluates in the global scope, by file. The first is the
// page's own tag.
const vendorScripts = [
  'renderer/js/external/mdb5/mdb.js',
  'renderer/js/external/jspdf/jspdf.js',
  'renderer/js/external/jspdf/plugin.autotable.js',
  'node_modules/@xterm/addon-fit/lib/addon-fit.js',
  'renderer/js/external/jqueryui/jqueryui.js',
  'renderer/js/external/jstree/jstree.js',
  'node_modules/jquery.json-viewer/json-viewer/jquery.json-viewer.js',
  'renderer/js/external/actual.js',
  'renderer/js/external/click_outside.js',
  'renderer/js/external/datetimepicker/datetimepicker.js',
  'renderer/js/external/coloris/coloris.js',
  'node_modules/chart.js/dist/chart.umd.js',
  'node_modules/monaco-editor/min/vs/loader.js',
  'renderer/js/external/tippyjs/popper.js',
  'renderer/js/external/tippyjs/tippy.js'
]

const pages = {
  intro: { entry: 'renderer/bundle/intro.entry.js' },
  main: {
    entry: 'renderer/bundle/main.entry.js',
    // Script-tag files of the page: written for the global scope.
    scripts: [
      'renderer/js/init.js',
      'renderer/js/libs.js',
      'renderer/js/globs.js',
      ...['core', 'treeview', 'extensions', 'crypto', 'is_ip', 'tool_paths', 'tree_node_html', 'ai_settings', 'ai_query', 'cql_session', 'app'].map((f) => `renderer/js/utils/${f}.js`),
      ...filesIn('renderer/js/events', { recursive: true })
    ],
    vendor: vendorScripts,
    // CommonJS modules asked for by a computed path (Path.join(__dirname, ...)).
    modules: [
      ...filesIn('custom_modules/renderer'),
      'renderer/js/external/s-ago.js',
      'renderer/js/external/json_to_table.js',
      'renderer/js/external/open_ssh_tunnel.js',
      'renderer/js/utils/cql_highlight.js'
    ],
    listings: ['custom_modules/renderer', 'renderer/js/events', 'localization'],
    json: filesIn('localization', { ext: '.json' }),
    // Asked for by name from inside a package or a vendor script, in a way
    // the bundler cannot follow (js-yaml hides its require of esprima; jsPDF
    // looks for worker_threads in a try; Buffer's package).
    extraNames: ['buffer', 'esprima', 'worker_threads']
  }
}

const pkg = JSON.parse(fs.readFileSync(path.join(repo, 'package.json'), 'utf8'))
pkg.version = releaseVersion('bundle') || pkg.version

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
    build.onLoad({ filter: /\.js$/, namespace: 'file' }, (args) => {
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

const stubs = path.join(adapters, 'stubs.js')
const adapterFiles = {
  electron: 'electron.js',
  'hash-wasm': 'hash-wasm.js',
  keytar: 'keytar.js',
  'node-rsa': 'node-rsa.js',
  'node-machine-id': 'machine-id.js',
  os: 'os.js'
}
// Modules a page cannot have: any use is reported and fails (stubs.js).
const unavailableModules = [
  'ssh2', 'net', 'zlib', 'child_process', 'better-sqlite3', 'port-get', 'sudo-prompt', 'node-cmd',
  'http', 'https', 'tls', 'dns', 'graceful-fs'
]
const fsModules = ['fs', 'fs-extra']
const standIns = ['v8-compile-cache', 'worker_threads', 'stream', 'crypto', 'events', 'util', 'assert', 'constants', 'process', 'open', 'jsonfile']
const shims = {
  '../main/config': path.join(repo, 'cmd', 'workbench', 'shim', 'main-config.js'),
  '../main/logging': path.join(repo, 'cmd', 'workbench', 'shim', 'main-logging.js')
}

// The Node modules of a page as virtual CommonJS files: the adapters, the
// stand-ins and the unavailable ones. An adapter that has a default export
// (a class, a function) is what require gives, as under Node.
const adapterPlugin = {
  name: 'workbench-adapters',
  setup(build) {
    const q = JSON.stringify
    build.onResolve({ filter: /^node:/ }, (args) => build.resolve(args.path.slice(5), { kind: args.kind, resolveDir: args.resolveDir, importer: args.importer }))
    build.onResolve({ filter: /^\.\.\/main\/(config|logging)$/ }, (args) => (shims[args.path] ? { path: shims[args.path] } : null))
    const names = [...Object.keys(adapterFiles), ...unavailableModules, ...fsModules, ...standIns]
    build.onResolve({ filter: new RegExp(`^(${names.map((n) => n.replace(/[.*+?^${}()|[\]\\/-]/g, '\\$&')).join('|')})$`) }, (args) => ({ path: args.path, namespace: 'adapter' }))
    build.onLoad({ filter: /.*/, namespace: 'adapter' }, (args) => {
      const name = args.path
      let contents
      if (adapterFiles[name]) contents = `var ns = require(${q(path.join(adapters, adapterFiles[name]))}); module.exports = 'default' in ns ? ns.default : ns`
      else if (fsModules.includes(name)) contents = `module.exports = require(${q(stubs)}).fsModule(${q(name)})`
      else if (standIns.includes(name)) contents = `module.exports = require(${q(stubs)}).stand[${q(name)}]()`
      else contents = `module.exports = require(${q(stubs)}).unavailableModule(${q(name)})`
      return { contents, loader: 'js', resolveDir: repo }
    })
  }
}

// The registry a page's entry imports as "bundle:registry": what its scripts
// ask for by name, the scripts' texts, the JSON files and the listings. It is
// generated from the page's list, so a file added to the source tree needs no
// edit here.
function registryPlugin(page) {
  return {
    name: 'workbench-registry',
    setup(build) {
      const q = JSON.stringify
      build.onResolve({ filter: /^bundle:registry$/ }, () => ({ path: 'registry', namespace: 'registry' }))
      build.onResolve({ filter: /^raw:/ }, (args) => ({ path: args.path.slice(4), namespace: 'raw' }))
      build.onLoad({ filter: /.*/, namespace: 'raw' }, (args) => ({ contents: `export default ${q(fs.readFileSync(args.path, 'utf8'))}`, loader: 'js' }))
      build.onLoad({ filter: /.*/, namespace: 'registry' }, () => {
        const globals = path.join(repo, 'renderer', 'bundle', 'globals.js')
        const lines = [`import { registerLazy, registerScript, registerAsset, registerListing } from ${q(globals)}`]

        // Packages and adapters that the scripts ask for with a literal name.
        const names = new Set(page.extraNames)
        for (const rel of page.scripts) {
          for (const m of read(rel).matchAll(/\brequire\(\s*(['"])([^'"]+)\1\s*\)/g)) {
            if (!m[2].startsWith('.') && !m[2].startsWith('/')) names.add(m[2])
          }
        }
        for (const name of [...names].sort()) lines.push(`registerLazy(${q(name)}, () => require(${q(name)}))`)

        // CommonJS modules asked for by a computed path, keyed by the path
        // they have on the source tree.
        for (const rel of page.modules) lines.push(`registerLazy(${q('/' + rel)}, () => require(${q(path.join(repo, rel))}))`)

        page.scripts.concat(page.vendor).forEach((rel, i) => {
          if (!exists(rel)) throw new Error(`${rel} does not exist`)
          lines.push(`import script${i} from ${q('raw:' + abs(rel))}`)
          lines.push(`registerScript(${q('/' + rel)}, script${i})`)
        })
        page.json.forEach((rel, i) => {
          lines.push(`import json${i} from ${q(path.join(repo, rel))}`)
          lines.push(`registerAsset(${q('/' + rel)}, json${i})`)
        })
        for (const dir of page.listings) {
          const names = fs.readdirSync(path.join(repo, dir), { withFileTypes: true }).filter((e) => !e.isDirectory() && !e.name.startsWith('.')).map((e) => e.name).sort()
          lines.push(`registerListing(${q('/' + dir)}, ${q(names)})`)
        }
        return { contents: lines.join('\n'), loader: 'js', resolveDir: repo }
      })
    }
  }
}

fs.mkdirSync(out, { recursive: true })
for (const f of fs.readdirSync(out)) if (f.endsWith('.js')) fs.rmSync(path.join(out, f))

// The metafile lists the files each bundle is made of; it gives the npm
// packages for the third-party notices.
const packagesList = path.resolve(process.env.BUNDLE_PACKAGES || path.join(repo, 'dist', 'bundle-packages.txt'))
fs.rmSync(packagesList, { force: true })
let failed = false
const bundled = new Set()
for (const [name, page] of Object.entries(pages)) {
  const result = await esbuild.build({
    metafile: true,
    absWorkingDir: repo,
    entryPoints: { [name]: path.join(repo, page.entry) },
    outdir: out,
    bundle: true,
    format: 'iife',
    // The renderer's code is written for Node, and the packages are taken as
    // Node takes them ("main", the node and require conditions), as in Electron;
    // the built-in modules are answered by the adapter plugin.
    platform: 'node',
    target: ['es2020'],
    legalComments: 'none',
    logLevel: 'info',
    inject: [path.join(repo, 'renderer', 'bundle', 'globals.js')],
    nodePaths: [nodeModules],
    alias: {
      path: path.join(nodeModules, 'path-browserify', 'index.js'),
      // Node's built-ins that have an npm package of the same behaviour.
      buffer: path.join(nodeModules, 'buffer', 'index.js'),
      string_decoder: path.join(nodeModules, 'string_decoder', 'lib', 'string_decoder.js'),
      // The package's Node build needs http; its browser build does not.
      axios: path.join(nodeModules, 'axios', 'dist', 'browser', 'axios.cjs')
    },
    plugins: [plugin, adapterPlugin, ...(page.scripts ? [registryPlugin(page)] : [])]
  })
  if (result.errors.length) failed = true
  if (process.env.BUNDLE_META) fs.writeFileSync(path.join(process.env.BUNDLE_META, name + '.meta.json'), JSON.stringify(result.metafile))
  for (const input of Object.keys(result.metafile?.inputs || {})) {
    const file = path.resolve(repo, input.replace(/^[a-z-]+:/, ''))
    const m = file.split(path.sep).join('/').match(/^(.*\/node_modules\/(?:@[^/]+\/)?[^/]+)\//)
    if (m) bundled.add(m[1])
  }
}
if (failed) process.exit(1)
fs.mkdirSync(path.dirname(packagesList), { recursive: true })
fs.writeFileSync(packagesList, [...bundled].sort().map((d) => path.relative(repo, d).split(path.sep).join('/') + '\n').join(''))
