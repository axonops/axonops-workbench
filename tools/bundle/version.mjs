// The release workflow sets VERSION from the tag. The repository's
// package.json keeps the last Electron version, so both the bundles (which
// inline the version) and the staged package.json take it from VERSION.
// Returns '' when VERSION is unset; exits when it is not x.y.z[-suffix].
export function releaseVersion (who) {
  const version = (process.env.VERSION || '').trim().replace(/^v/, '')
  if (version && !/^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$/.test(version)) {
    console.error(`${who}: VERSION ${version} is not x.y.z[-suffix]`)
    process.exit(1)
  }
  return version
}
