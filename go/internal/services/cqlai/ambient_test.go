package cqlai

import "testing"

func TestRCMentionsCredentials(t *testing.T) {
	tests := []struct {
		name string
		rc   string
		want bool
	}{
		{"empty", "", false},
		{"no credentials", "[connection]\nhostname = h\nport = 9042\n", false},
		{"username", "[authentication]\nusername = u\n", true},
		{"password upper case", "[authentication]\nPASSWORD = p\n", true},
		{"credentials file", "[authentication]\ncredentials = ~/.cassandra/credentials\n", true},
		{"indented", "[authentication]\n   \tusername = u\n", true},
		{"windows line ends", "[authentication]\r\npassword = p\r\n", true},
		{"semicolon comment", "[authentication]\n; username = u\n; password = p\n", false},
		{"hash comment", "[authentication]\n# credentials = x\n  # password = p\n", false},
		{"comment then real entry", "# username = u\n[authentication]\nusername = u\n", true},
		{"comment mentioning it above a plain file", ";credentials file\n[connection]\nhostname = h\n", false},
		{"not at the start is not a comment", "[authentication]\nkeyspace = x ; username\n", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := rcMentionsCredentials(tc.rc); got != tc.want {
				t.Fatalf("rcMentionsCredentials = %v, want %v", got, tc.want)
			}
		})
	}
}
