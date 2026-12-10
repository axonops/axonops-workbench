//go:build !(darwin && cgo)

package biometric

// Platform returns the authenticator of this system. Windows Hello and the
// Linux options are not wired yet, and a macOS build without cgo cannot reach
// LocalAuthentication, so the check is never available here.
func Platform() Authenticator { return none{} }
