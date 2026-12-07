//go:build windows

package legacyfile

import "os"

// Windows has no no-follow open. readRegular has already checked the last part
// is not a link, and compares what was opened with what it checked.
func openNoFollow(path string) (*os.File, error) { return os.Open(path) }

func isLinkError(error) bool { return false }

func ownedByUser(os.FileInfo) bool { return true }
