package machineid

import (
	"errors"
	"os"
)

// The systemd and D-Bus locations of the machine ID, in the order node-machine-id tries them.
var linuxPaths = []string{"/var/lib/dbus/machine-id", "/etc/machine-id"}

func platformSource() (string, error) {
	for _, p := range linuxPaths {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return string(b), nil
		}
	}
	return "", errors.New("no machine id file")
}
