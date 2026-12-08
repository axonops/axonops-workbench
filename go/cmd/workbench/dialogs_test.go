package main

import "testing"

func TestPattern(t *testing.T) {
	if got := pattern([]string{"pem", "key"}); got != "*.pem;*.key" {
		t.Fatalf("pattern = %q", got)
	}
}

func TestSingle_CancelledDialogIsNoSelection(t *testing.T) {
	if got, err := single("", nil); got != nil || err != nil {
		t.Fatalf("single(empty) = %v, %v", got, err)
	}
	if got, _ := single("/a/b", nil); len(got) != 1 || got[0] != "/a/b" {
		t.Fatalf("single = %v", got)
	}
}
