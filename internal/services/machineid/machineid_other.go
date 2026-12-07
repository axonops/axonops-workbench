//go:build !linux && !darwin && !windows

package machineid

import "errors"

func platformSource() (string, error) { return "", errors.New("unsupported platform") }
