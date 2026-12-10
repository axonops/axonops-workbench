// Copies the files a packaged Go build serves into cmd/workbench/embedded/,
// where go:embed picks them up (it cannot reach outside the Go module). The
// layout is the virtual one the asset handler serves (see assets.go):
//
//   renderer/  custom_modules/renderer/  custom_modules/main/consts.js
//   localization/  package.json  node_modules/<the packages the pages fetch>
//
// Only the npm packages (and, for the large ones, the sub-folders) that the
// renderer loads by path are copied; the list below mirrors the
// Path.join(..., 'node_modules', ...) uses in renderer/js/init.js, intro.js and
// the vendor scripts of tools/bundle/build.mjs. Add a package here when the
// renderer starts loading another one by path. Source maps, type
// declarations, markdown and test folders are left out, as electron-builder did.
//
// usage: node tools/bundle/stage.mjs [--node-modules <dir>] [--out <dir>]
//   --node-modules (or BUNDLE_NODE_MODULES): where the packages are read from
//   (default: the repository's node_modules, installed by npm ci --ignore-scripts).
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const args = process.argv.slice(2)
const opt = (name, env, dflt) => {
  const i = args.indexOf(name)
  return path.resolve(i >= 0 ? args[i + 1] : (env && process.env[env]) || dflt)
}
const nodeModules = opt('--node-modules', 'BUNDLE_NODE_MODULES', path.join(repo, 'node_modules'))
const out = opt('--out', null, path.join(repo, 'cmd', 'workbench', 'embedded'))

// [package, sub-paths, optional]; no sub-paths: the whole package folder.
// ldrs is optional: intro.js imports it but package.json does not declare it
// (the import fails in the Electron build too), so it is copied when present.
const packages = [
  ['material-components-web', ['dist']],
  ['material-icons', ['iconfont']],
  ['tabulator-tables', ['dist/css']],
  ['@xterm', null],
  ['jquery.json-viewer', ['json-viewer']],
  ['chart.js', ['dist']],
  ['text-extensions', null],
  ['tinykeys', ['dist']],
  ['monaco-editor', ['min/vs']],
  ['highlight.js', ['styles/hybrid.css']],
  ['url-join', ['lib']],
  ['ldrs', ['dist'], true]
]

const skipDir = new Set(['.git', '.github', 'test', 'tests', '__tests__', '__mocks__', 'example', 'examples', 'doc', 'docs', 'src', 'node_modules'])
const skipFile = (n) => n.startsWith('.') || /\.(map|md|ts|tsx)$/.test(n) || /^(LICENSE|LICENCE)(\..*)?$/i.test(n)
// electron-builder dropped the other Tabulator and Material Icons variants too.
const skipPath = (rel) =>
  /tabulator_(bootstrap|bulma|materialize|midnight|modern|semanticui|simple|site\.min)/.test(rel) || /\/tabulator\.min\.css$/.test(rel) ||
  /iconfont\/material-icons-(outlined|round|sharp|two-tone)\./.test(rel) ||
  /material-components-web\.(js|css|min\.js)$/.test(rel)

let count = 0
function copy(src, dst, filter = true) {
  const st = fs.lstatSync(src)
  if (st.isSymbolicLink()) return // a link could lead out of the tree
  if (st.isDirectory()) {
    for (const e of fs.readdirSync(src).sort()) {
      const child = path.join(src, e)
      if (filter && fs.lstatSync(child).isDirectory() && skipDir.has(e)) continue
      copy(child, path.join(dst, e), filter)
    }
    return
  }
  if (filter && (skipFile(path.basename(src)) || skipPath(src.split(path.sep).join('/')))) return
  fs.mkdirSync(path.dirname(dst), { recursive: true })
  fs.copyFileSync(src, dst)
  count++
}

// Start clean: everything but the placeholder.
fs.mkdirSync(out, { recursive: true })
for (const e of fs.readdirSync(out)) if (e !== '.gitkeep') fs.rmSync(path.join(out, e), { recursive: true, force: true })

const own = [
  ['renderer', 'renderer'],
  ['custom_modules/renderer', 'custom_modules/renderer'],
  ['custom_modules/main/consts.js', 'custom_modules/main/consts.js'],
  ['localization', 'localization'],
  ['package.json', 'package.json']
]
// The app's own files are copied as they are, bar source maps and markdown.
for (const [from, to] of own) {
  const src = path.join(repo, from)
  if (!fs.existsSync(src)) { console.error(`stage: ${from} is missing`); process.exit(1) }
  const before = count
  copy(src, path.join(out, to), false)
  if (count === before) { console.error(`stage: ${from} is empty`); process.exit(1) }
}
// The release workflow sets VERSION from the tag; the pages read the app's
// version from package.json, so the staged copy has to carry it.
const version = (process.env.VERSION || '').trim().replace(/^v/, '')
if (version) {
  if (!/^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$/.test(version)) { console.error(`stage: VERSION ${version} is not x.y.z[-suffix]`); process.exit(1) }
  const pkgPath = path.join(out, 'package.json')
  const pkg = JSON.parse(fs.readFileSync(pkgPath, 'utf8'))
  pkg.version = version
  fs.writeFileSync(pkgPath, JSON.stringify(pkg, null, 2) + '\n')
  console.log(`stage: package.json version ${version}`)
}
for (const f of fs.readdirSync(path.join(out, 'renderer'), { recursive: true })) {
  if (/\.(map|md)$/.test(f)) fs.rmSync(path.join(out, 'renderer', f))
}

const missing = []
for (const [pkg, subs, optional] of packages) {
  const base = path.join(nodeModules, pkg)
  if (!fs.existsSync(base)) {
    if (optional) console.warn(`stage: optional package ${pkg} not installed`)
    else missing.push(pkg)
    continue
  }
  for (const sub of subs || ['']) {
    const src = path.join(base, sub)
    if (!fs.existsSync(src)) { missing.push(`${pkg}/${sub}`); continue }
    copy(src, path.join(out, 'node_modules', pkg, sub))
  }
}
if (missing.length) {
  console.error(`stage: not found in ${nodeModules}: ${missing.join(', ')}\nrun "npm ci --ignore-scripts" in ${repo}`)
  process.exit(1)
}
console.log(`stage: ${count} files into ${out}`)
