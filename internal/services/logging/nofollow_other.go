//go:build !unix

package logging

// noFollow is unavailable here; log files are still created exclusively.
const noFollow = 0
