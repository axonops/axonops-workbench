package docker

import (
	"regexp"
	"strings"
)

// Migration of project files made by older versions: the axon-dash service
// then set its server address with a sed command, which newer images do not
// honour; it now takes AXONSERVER_PRIVATE_ENDPOINTS. This is a line by line
// port of the Electron migration, which edits text rather than parsing YAML.

const (
	defaultEndpoint = "http://axon-server:8080"
	envLine         = "AXONSERVER_PRIVATE_ENDPOINTS="
	dashConf        = "/etc/axonops/axon-dash.yml"
)

var (
	// reEndpoint reads the address a sed command writes: the replacement
	// side, which starts with a URL. The pattern side (`private_endpoints:.*`)
	// does not.
	reEndpoint     = regexp.MustCompile(`private_endpoints:\s*(https?://[^|'"\s\\]+)`)
	reServiceStart = regexp.MustCompile(`^\s{0,2}\w[-\w]*:\s*$`)
	reManyBlank    = regexp.MustCompile(`\n\n\n+`)
	reLeadIndent   = regexp.MustCompile(`^(\s*)`)
)

// migrateCompose returns the migrated text and true when the file needs and
// gets the change. endpoint is validated: it is written into a file the
// containers tool reads.
func migrateCompose(content string) (string, bool) {
	lines := strings.Split(content, "\n")
	hasConf := strings.Contains(content, dashConf)
	hasSed := false
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.Contains(line, "sed") && (strings.Contains(line, dashConf) || hasConf) {
			hasSed = true
			break
		}
	}
	if !hasSed || !strings.Contains(content, "private_endpoints") {
		return content, false
	}

	endpoint := defaultEndpoint
	var out []string
	inDash, modified, done := false, false, false
	dashStart := 0
	finish := func() {
		if !inDash {
			return
		}
		inDash = false
		if !modified || done {
			return
		}
		block, ok := addEnv(out[dashStart:], endpoint)
		if !ok {
			modified = false
			return
		}
		out = append(out[:dashStart:dashStart], block...)
		done = true
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		t := strings.TrimSpace(line)

		if t == "axon-dash:" && indentOf(line) <= 2 && !done {
			finish()
			inDash = true
			dashStart = len(out)
			out = append(out, line)
			continue
		}
		if inDash && reServiceStart.MatchString(line) {
			finish()
		}
		if inDash && strings.HasPrefix(t, "command:") {
			cmd := line
			j := i + 1
			// The command ends at the next line indented no deeper than the
			// key, except a list item at the same indent, which is part of a
			// sequence written under it. (The Electron version stopped at
			// `word:`, which a service name with a hyphen does not match, so
			// it dropped the service that followed.)
			for j < len(lines) && isCommandLine(lines[j], line) {
				cmd += "\n" + lines[j]
				j++
			}
			if strings.Contains(cmd, "sed") && strings.Contains(cmd, dashConf) && strings.Contains(cmd, "private_endpoints") {
				modified = true
				if all := reEndpoint.FindAllStringSubmatch(cmd, -1); len(all) > 0 {
					for _, m := range all {
						if validEndpoint(m[1]) {
							endpoint = m[1]
						}
					}
				}
				i = j - 1
				continue
			}
		}
		out = append(out, line)
	}
	finish()
	if !modified {
		return content, false
	}
	return reManyBlank.ReplaceAllString(strings.Join(out, "\n"), "\n\n"), true
}

func isCommandLine(next, key string) bool {
	if strings.TrimSpace(next) == "" {
		return true
	}
	ni, ki := indentOf(next), indentOf(key)
	return ni > ki || (ni == ki && strings.HasPrefix(strings.TrimSpace(next), "-"))
}

// addEnv sets the server address in the environment of a service, given as
// the lines from its name line to its end. The variable goes after the last
// item of an existing environment block, in the form (list or map) that
// block uses, or a new block is added at the end of the service. It reports
// false when the environment is written in a form this cannot extend.
func addEnv(block []string, endpoint string) ([]string, bool) {
	body := func(l string) bool {
		t := strings.TrimSpace(l)
		return t != "" && !strings.HasPrefix(t, "#")
	}
	child := ""
	last := 0 // index of the last line of the service that is not blank or a comment
	for i := 1; i < len(block); i++ {
		if !body(block[i]) {
			continue
		}
		if child == "" {
			child = reLeadIndent.FindString(block[i])
		}
		last = i
		if strings.Contains(block[i], "AXONSERVER_PRIVATE_ENDPOINTS") {
			return block, true
		}
	}
	if child == "" {
		return nil, false
	}
	for i := 1; i < len(block); i++ {
		t := strings.TrimSpace(block[i])
		if !body(block[i]) || indentOf(block[i]) != len(child) || !strings.HasPrefix(t, "environment:") {
			continue
		}
		if strings.TrimSpace(strings.TrimPrefix(t, "environment:")) != "" {
			return nil, false
		}
		end, itemIndent, isList := i, child+"  ", true
		first := true
		for j := i + 1; j < len(block); j++ {
			if !body(block[j]) {
				continue
			}
			tj := strings.TrimSpace(block[j])
			if indentOf(block[j]) < len(child) || (indentOf(block[j]) == len(child) && !strings.HasPrefix(tj, "-")) {
				break
			}
			if first {
				first = false
				itemIndent = reLeadIndent.FindString(block[j])
				isList = strings.HasPrefix(tj, "-")
			}
			end = j
		}
		item := itemIndent + "- " + envLine + endpoint
		if !isList {
			item = itemIndent + strings.TrimSuffix(envLine, "=") + ": " + endpoint
		}
		return insertAt(block, end+1, item), true
	}
	return insertAt(block, last+1, child+"environment:", child+"  - "+envLine+endpoint), true
}

func insertAt(block []string, at int, add ...string) []string {
	out := make([]string, 0, len(block)+len(add))
	out = append(out, block[:at]...)
	out = append(out, add...)
	return append(out, block[at:]...)
}

// validEndpoint accepts an http(s) URL made of plain characters, so nothing
// that is YAML syntax can be injected through the extracted text.
func validEndpoint(e string) bool {
	if len(e) == 0 || len(e) > 256 {
		return false
	}
	if !strings.HasPrefix(e, "http://") && !strings.HasPrefix(e, "https://") {
		return false
	}
	for _, r := range e {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("-._:/", r):
		default:
			return false
		}
	}
	return true
}
