//go:build !unix

package files

// Without O_NOFOLLOW the final component is checked with Lstat before it is
// opened, and os.Root still refuses links that leave the root.
const (
	noFollow = 0
	nonBlock = 0
)
