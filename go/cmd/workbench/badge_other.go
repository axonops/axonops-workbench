//go:build !darwin

package main

// SetBadge does nothing off macOS: the renderer only asks there, and the
// other platforms' taskbar badges need a different kind of icon.
func (h *wailsHost) SetBadge(int) {}
