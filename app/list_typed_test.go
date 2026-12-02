package main

import "testing"

// A list field without a names file (like PT_BLOCKED_PATHS) takes typed values:
// paths must pass the server-side check, quotes and $ must not.
func TestListFieldTakesTypedPaths(t *testing.T) {
	f := Field{Key: "PT_BLOCKED_PATHS", Label: "Blocked paths", Type: "list"}
	if err := checkField(f, "~/.config/abc,~/.config/other-app"); err != nil {
		t.Fatalf("paths refused: %v", err)
	}
	for _, bad := range []string{`~/a"b`, "~/a$b", "~/a`b", `~/a\b`} {
		if err := checkField(f, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	withPattern := Field{Key: "X", Label: "X", Type: "list", Pattern: "~/[A-Za-z0-9._/-]+"}
	if err := checkField(withPattern, "~/ok/path,/etc/passwd"); err == nil {
		t.Error("pattern not enforced per item")
	}
}
