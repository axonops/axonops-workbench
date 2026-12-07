//go:build !unix

package main

import "io/fs"

// The system temp folder is per user here, so there is no foreign owner to
// guard against.
func ownedByCurrentUser(fs.FileInfo) bool { return true }
