package machineid

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"time"
)

var uuidLine = regexp.MustCompile(`"IOPlatformUUID"\s*=\s*"([0-9A-Fa-f-]{8,64})"`)

func platformSource() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return "", err
	}
	m := uuidLine.FindSubmatch(out)
	if m == nil {
		return "", errors.New("no platform uuid")
	}
	return string(m[1]), nil
}
