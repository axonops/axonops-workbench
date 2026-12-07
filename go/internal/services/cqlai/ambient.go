package cqlai

import "strings"

// rcMentionsCredentials reports whether the text of a cqlshrc names
// credentials: a username, a password or a credentials file. It reads lines
// the way cqlai does (trimmed, and a line that starts with ';' or '#' is a
// comment), so a commented-out entry does not count and an active one never
// goes unnoticed. The check is deliberately crude and errs towards true.
func rcMentionsCredentials(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "username") || strings.Contains(line, "password") || strings.Contains(line, "credentials") {
			return true
		}
	}
	return false
}
