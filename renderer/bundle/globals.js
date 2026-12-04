// The require of the bundles, supplied to every bundled file by esbuild's
// "inject". Requests with a literal name are resolved at build time; this
// handles the ones whose request is computed (Path.join(__dirname, ...)) and
// so cannot be followed. Each is an absolute path on the source tree's layout
// (the build gives every file its __dirname on that layout) and is registered
// in modules.js with the module bundled in its place. Anything else fails
// loudly. This file imports nothing but "path", so that a module that calls
// bundleRequire while it loads cannot meet it half initialised.
import path from 'path'

// The path module, for the computed requests: a file that builds one with
// Path.join may not have a Path of its own (consts.js relies on a global).
export const bundlePath = path

const known = new Map()

export function registerModule(request, exported) {
  known.set(request, exported)
}

export function bundleRequire(request) {
  const key = path.normalize(String(request)).replace(/\.js$/, '')
  if (known.has(key)) return known.get(key)
  throw new Error(`Cannot find module '${request}' in the bundle`)
}
