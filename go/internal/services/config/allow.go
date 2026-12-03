package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// allowedSettings lists what the webview may write through Service.Set.
//
// Derivation: the keys of config/app-config.cfg that the Electron renderer
// writes. renderer/js/events/common/settings.js (save settings, lines
// 110-123) sets loggingEnabled, localClusters, cqlSnippetsAuthorName,
// containersManagementTool, axonOpsIntegration, limit.sessions, limit.sandbox,
// ui.language, updates.checkForUpdates, updates.autoUpdate and
// containersManagementToolsPaths.<tool>; renderer/js/events/docker.js:73 sets
// features.containersManagementTool; main/ipc.js sets
// security.cassandraCopyrightAcknowledged to "true". Nothing in renderer/ or
// main/ writes ui.theme, limit.insertBlobSize or sshtunnel.*, so those are
// read-only here (Go code can still change them through Store).
var allowedSettings = map[[2]string]func(string) error{
	{"security", "loggingEnabled"}:                 boolValue,
	{"security", "cassandraCopyrightAcknowledged"}: enumValue("true"),
	{"features", "localClusters"}:                  boolValue,
	{"features", "axonOpsIntegration"}:             boolValue,
	{"features", "cqlSnippetsAuthorName"}:          textValue(128),
	{"features", "containersManagementTool"}:       enumValue("none", "docker", "podman"),
	{"limit", "sessions"}:                          intValue(1, 1000),
	{"limit", "sandbox"}:                           intValue(1, 1000),
	{"ui", "language"}:                             languageValue,
	{"updates", "checkForUpdates"}:                 boolValue,
	{"updates", "autoUpdate"}:                      boolValue,
	{"containersManagementToolsPaths", "docker"}:   pathListValue,
	{"containersManagementToolsPaths", "podman"}:   pathListValue,
}

var errBadValue = errors.New("bad value")

func boolValue(v string) error { return enumValue("true", "false")(v) }

func enumValue(options ...string) func(string) error {
	return func(v string) error {
		for _, o := range options {
			if v == o {
				return nil
			}
		}
		return errBadValue
	}
}

// intValue accepts canonical decimal integers only ("07" and "+7" are not).
func intValue(lo, hi int) func(string) error {
	return func(v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || strconv.Itoa(n) != v || n < lo || n > hi {
			return errBadValue
		}
		return nil
	}
}

func textValue(maxBytes int) func(string) error {
	return func(v string) error {
		if len(v) > maxBytes || !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl) {
			return errBadValue
		}
		return nil
	}
}

// The language key is the base name of a localization/*.json file.
var languageRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)

func languageValue(v string) error {
	if !languageRe.MatchString(v) {
		return errBadValue
	}
	return nil
}

const (
	maxPathListBytes = 4096
	maxPathListItems = 16
)

// pathListValue validates the "extra paths" a user adds for a container tool:
// a '|'-separated list of absolute, existing folders (settings.js:667-690).
// docker.js quotes each item into the PATH of spawned commands, so quotes,
// '$', backticks and control characters are refused.
func pathListValue(v string) error {
	if v == "" {
		return nil
	}
	if len(v) > maxPathListBytes || !utf8.ValidString(v) {
		return errBadValue
	}
	items := strings.Split(v, "|")
	if len(items) > maxPathListItems {
		return errBadValue
	}
	for _, p := range items {
		if p == "" {
			continue
		}
		if strings.ContainsAny(p, "\"'`$") || strings.ContainsFunc(p, unicode.IsControl) || !filepath.IsAbs(p) {
			return errBadValue
		}
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			return errBadValue
		}
	}
	return nil
}
