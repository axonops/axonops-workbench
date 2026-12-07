//go:build !linux

package docker

// inGroup is only meaningful on Linux, where the engine socket is owned by
// the docker group; elsewhere there is nothing to check and access is
// assumed.
func inGroup(string) bool { return true }
