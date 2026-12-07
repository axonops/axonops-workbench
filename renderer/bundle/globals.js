// The require of the bundles, supplied to every bundled file by esbuild's
// "inject". Requests with a literal name are resolved at build time; this
// handles the ones whose request is computed (Path.join(__dirname, ...)) and
// so cannot be followed. Each is an absolute path on the source tree's layout
// (the build gives every file its __dirname on that layout) and is registered
// in modules.js with the module bundled in its place. Anything else fails
// loudly. This file imports nothing but "path", so that a module that calls
// bundleRequire while it loads cannot meet it half initialised.
//
// A page that runs from a bundle has no loader at all, so everything the
// loader used to fetch is registered here at build time: modules (evaluated
// the first time they are asked for, as a file was), the texts of the
// scripts the page evaluates in place of loadScript, the JSON files it reads
// and the folder listings it asks for.
import path from 'path'

// The path module, for the computed requests: a file that builds one with
// Path.join may not have a Path of its own (consts.js relies on a global).
export const bundlePath = path

const known = new Map()
const lazy = new Map()
const scripts = new Map()
const assets = new Map()
const listings = new Map()

export function keyOf(request) {
  return path.normalize(String(request)).replace(/\.js$/, '')
}

export function registerModule(request, exported) {
  known.set(keyOf(request), exported)
}

// loader returns the module; it is the bundler's own once-only wrapper, so
// asking again (or while it loads) gives what Node's cache would.
export function registerLazy(request, loader) {
  lazy.set(keyOf(request), loader)
}

export function hasModule(request) {
  const key = keyOf(request)
  return known.has(key) || lazy.has(key)
}

export function bundleRequire(request) {
  const key = keyOf(request)
  if (known.has(key)) return known.get(key)
  if (lazy.has(key)) return lazy.get(key)()
  throw new Error(`Cannot find module '${request}' in the bundle`)
}

// Scripts the page evaluates in the global scope, keyed by their path on the
// source tree's layout.
export function registerScript(file, text) {
  scripts.set(path.normalize(file), text)
}

export function scriptText(file) {
  return scripts.get(path.normalize(file))
}

// Parsed JSON files and the names in a folder, keyed the same way.
export function registerAsset(file, value) {
  assets.set(path.normalize(file), value)
}

export function asset(file) {
  return assets.get(path.normalize(file))
}

export function registerListing(folder, names) {
  listings.set(path.normalize(folder).replace(/\/$/, ''), names)
}

export function listing(folder) {
  return listings.get(path.normalize(String(folder)).replace(/\/$/, ''))
}
