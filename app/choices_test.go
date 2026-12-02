package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeChoices(t *testing.T, path string, choices []choice) {
	t.Helper()

	data, _ := json.Marshal(choiceList{Updated: "2026-11-12T17:00:00Z", Choices: choices})
	os.MkdirAll(filepath.Dir(path), 0o700)

	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

var sampleChoices = []choice{
	{Value: "120363412220169356@g.us", Label: "MotoOne", Detail: "Group · 6 members"},
	{Value: "436641111111@chat.example", Label: "Mike Tyler", Detail: "+436641111111"},
	{Value: "436642222222@chat.example", Label: "Mike (Work)", Detail: "+436642222222"},
	{Value: "436643333333@chat.example", Label: "Jürgen Mikesch", Detail: "+436643333333"},
	{Value: "436644444444@chat.example", Label: "Anna", Detail: "+436644444444"},
	{Value: "99@lid", Label: "Lena", Detail: "number hidden"},
	{Value: "bad,value", Label: "Broken"},
	{Value: "", Label: "Empty"},
}

func TestSearchChoices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat-list.json")
	writeChoices(t, path, sampleChoices)

	list, err := loadChoices(path)
	if err != nil {
		t.Fatal(err)
	}

	labels := func(q string) string {
		res, _ := list.search(q)
		out := make([]string, len(res))

		for i, c := range res {
			out[i] = c.Label
		}

		return strings.Join(out, ", ")
	}

	cases := map[string]string{
		"mike":        "Mike Tyler, Mike (Work), Jürgen Mikesch", // names starting with it first
		"MIKE work":   "Mike (Work)",
		"jurgen":      "Jürgen Mikesch",
		"0664 111":    "Mike Tyler", // national format
		"+43 664 222": "Mike (Work)",
		"moto":        "MotoOne",
		"group":       "MotoOne",
		"hidden":      "Lena",
		"   ":         "",
		"nobody":      "",
		"broken":      "", // invalid values are dropped
	}
	for q, want := range cases {
		if got := labels(q); got != want {
			t.Errorf("search(%q) = %q, want %q", q, got, want)
		}
	}

	var many []choice
	for i := range 45 {
		many = append(many, choice{Value: fmt.Sprintf("4366400000%02d", i), Label: fmt.Sprintf("Max %02d", i)})
	}

	writeChoices(t, path, many)
	os.Chtimes(path, time.Now().Add(time.Minute), time.Now().Add(time.Minute)) // a newer file is read again

	list, _ = loadChoices(path)
	if res, total := list.search("max"); len(res) != maxResults || total != 45 {
		t.Errorf("limit: %d results of %d", len(res), total)
	}
}

func TestLoadChoicesChecks(t *testing.T) {
	dir := t.TempDir()

	if _, err := loadChoices(filepath.Join(dir, "nope.json")); err != errNoChoices {
		t.Errorf("missing file: %v", err)
	}

	loose := filepath.Join(dir, "loose.json")
	writeChoices(t, loose, sampleChoices)
	os.Chmod(loose, 0o666)

	if _, err := loadChoices(loose); err == nil {
		t.Error("file others can change accepted")
	}

	link := filepath.Join(dir, "link.json")
	good := filepath.Join(dir, "good.json")
	writeChoices(t, good, sampleChoices)
	os.Symlink(good, link)

	if _, err := loadChoices(link); err == nil {
		t.Error("link accepted")
	}

	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte("{not json"), 0o600)

	if _, err := loadChoices(bad); err == nil {
		t.Error("broken file accepted")
	}
}

func TestDescribeAndSplit(t *testing.T) {
	if got := splitList(" a, b,,a , c "); strings.Join(got, "|") != "a|b|c" {
		t.Errorf("splitList = %q", got)
	}

	path := filepath.Join(t.TempDir(), "c.json")
	writeChoices(t, path, sampleChoices)
	list, _ := loadChoices(path)

	got := describe([]string{"120363412220169356@g.us", "436649999999", "1@g.us"}, list)
	want := []choice{
		{Value: "120363412220169356@g.us", Label: "MotoOne", Detail: "Group · 6 members"},
		{Value: "436649999999", Label: "+436649999999"},
		{Value: "1@g.us", Label: "1@g.us"},
	}

	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("describe = %+v", got)
	}
}

func TestChoicesFileRules(t *testing.T) {
	p := testPaths(t)
	m := &Manifest{}

	for file, ok := range map[string]bool{
		"~/.local/state/example-mcp/chat-list.json": true,
		"~/.config/x/list.json":                      true,
		"~/.ssh/known_hosts":                         false,
		"/etc/passwd":                                false,
		"~/.local/state/mcp-settings/audit.log":  false,
		"~/.config/mcp-settings/auth.json":       false,
		"~/.local/state/../../.bashrc":               false,
	} {
		_, err := m.choicesFile(p, Field{Choices: file})
		if (err == nil) != ok {
			t.Errorf("%s: err %v", file, err)
		}
	}

	base := `{"id":"x","name":"X","settings":[{"title":"T","file":"~/.config/x/env","fields":[%s]}]}`
	for name, field := range map[string]string{
		"choices on a string": `{"key":"A","label":"A","type":"string","choices":"~/.config/x/l.json"}`,
		"choices outside":     `{"key":"A","label":"A","type":"list","choices":"~/x.json"}`,
		"bad list pattern":    `{"key":"A","label":"A","type":"list","pattern":"("}`,
	} {
		if _, err := parseManifest(p, []byte(fmt.Sprintf(base, field))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	if _, err := parseManifest(p, []byte(fmt.Sprintf(base, `{"key":"A","label":"A","type":"list","pattern":"[0-9]+","choices":"~/.local/state/x/l.json"}`))); err != nil {
		t.Errorf("good list field refused: %v", err)
	}
}
