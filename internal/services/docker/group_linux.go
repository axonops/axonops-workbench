//go:build linux

package docker

import (
	"os"
	"os/user"
	"strconv"
)

// inGroup reports whether the process has the named group among its groups,
// which is what `groups` printed in the Electron app.
func inGroup(name string) bool {
	gids, err := os.Getgroups()
	if err != nil {
		return false
	}
	for _, gid := range gids {
		g, err := user.LookupGroupId(strconv.Itoa(gid))
		if err == nil && g.Name == name {
			return true
		}
	}
	return false
}
