package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShippedConnectorsAreValid(t *testing.T) {
	p := testPaths(t)

	for _, id := range []string{"system"} {
		raw, err := os.ReadFile(filepath.Join("..", "connectors", id, manifestName))
		if err != nil {
			t.Fatal(err)
		}

		data := []byte(strings.ReplaceAll(string(raw), "@SFX@", "-test"))

		m, err := parseManifest(p, data)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}

		if m.ID != id {
			t.Errorf("%s: id %q", id, m.ID)
		}

		for _, a := range m.Actions {
			args, err := m.command(p, a)
			if err != nil {
				t.Errorf("%s/%s: %v", id, a.ID, err)
			}

			if strings.Contains(strings.Join(args, " "), "~") || strings.Contains(args[0], "$PREFIX") {
				t.Errorf("%s/%s: not expanded: %v", id, a.ID, args)
			}
		}
	}
}

func TestManifestRejects(t *testing.T) {
	p := testPaths(t)
	base := `{"id":"x","name":"X","services":[{"name":"svc"}],%s}`

	cases := map[string]string{
		"unknown field":       `"settings":[],"evil":1`,
		"bad type":            `"settings":[{"title":"T","file":"~/.config/x/env","fields":[{"key":"A","label":"A","type":"color"}]}]`,
		"file outside config": `"settings":[{"title":"T","file":"~/.ssh/config","fields":[{"key":"A","label":"A","type":"string"}]}]`,
		"absolute file":       `"settings":[{"title":"T","file":"/etc/passwd","fields":[{"key":"A","label":"A","type":"string"}]}]`,
		"dotdot file":         `"settings":[{"title":"T","file":"~/.config/../.bashrc","fields":[{"key":"A","label":"A","type":"string"}]}]`,
		"own files":           `"settings":[{"title":"T","file":"~/.config/mcp-settings/auth.json","fields":[{"key":"A","label":"A","type":"string"}]}]`,
		"bad key":             `"settings":[{"title":"T","file":"~/.config/x/env","fields":[{"key":"A B","label":"A","type":"string"}]}]`,
		"unknown restart":     `"settings":[{"title":"T","file":"~/.config/x/env","restart":["other"],"fields":[{"key":"A","label":"A","type":"string"}]}]`,
		"enum without opts":   `"settings":[{"title":"T","file":"~/.config/x/env","fields":[{"key":"A","label":"A","type":"enum"}]}]`,
		"program outside bin": `"actions":[{"id":"a","label":"A","category":"status","command":["/system/bin/sh","-c","id"]}]`,
		"program in subdir":   `"actions":[{"id":"a","label":"A","category":"status","command":["~/bin/sub/x"]}]`,
		"prefix escape":       `"actions":[{"id":"a","label":"A","category":"status","command":["$PREFIX/bin/../../x"]}]`,
		"bad category":        `"actions":[{"id":"a","label":"A","category":"root","command":["~/bin/x"]}]`,
		"timeout too long":    `"actions":[{"id":"a","label":"A","category":"status","command":["~/bin/x"],"timeout":99999}]`,
		"control char arg":    `"actions":[{"id":"a","label":"A","category":"status","command":["~/bin/x","a\nb"]}]`,
	}

	for name, extra := range cases {
		if _, err := parseManifest(p, []byte(strings.Replace(base, "%s", extra, 1))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	for _, bad := range []string{`{"id":"Bad ID","name":"X"}`, `{"id":"x","name":""}`, `{"id":"x","name":"X"} {}`} {
		if _, err := parseManifest(p, []byte(bad)); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}

	// a link to outside ~/.config is refused
	if err := os.Symlink(filepath.Join(p.Home, ".ssh"), filepath.Join(p.Home, ".config", "link")); err != nil {
		t.Fatal(err)
	}

	os.MkdirAll(filepath.Join(p.Home, ".ssh"), 0o700)

	if _, err := parseManifest(p, []byte(`{"id":"x","name":"X","settings":[{"title":"T","file":"~/.config/link/env","fields":[{"key":"A","label":"A","type":"string"}]}]}`)); err == nil {
		t.Error("link out of ~/.config accepted")
	}
}

func TestConnectorStates(t *testing.T) {
	p := testPaths(t)
	good := `{"id":"demo","name":"Demo"}`

	installConnector(t, p, "demo", good)
	installConnector(t, p, "wrongid", `{"id":"other","name":"Other"}`)
	installConnector(t, p, "loose", `{"id":"loose","name":"Loose"}`)
	os.Chmod(filepath.Join(p.Connectors, "loose", manifestName), 0o666)

	os.MkdirAll(filepath.Join(p.Connectors, "linked"), 0o700)
	os.WriteFile(filepath.Join(p.Home, "real.json"), []byte(`{"id":"linked","name":"Linked"}`), 0o600)
	os.Symlink(filepath.Join(p.Home, "real.json"), filepath.Join(p.Connectors, "linked", manifestName))

	states := func() map[string]string {
		cs, err := loadConnectors(p)
		if err != nil {
			t.Fatal(err)
		}

		m := map[string]string{}
		for _, c := range cs {
			m[c.ID] = c.State
		}

		return m
	}

	got := states()
	want := map[string]string{"demo": stateNew, "wrongid": stateBroken, "loose": stateBroken, "linked": stateBroken}

	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: state %q, want %q", id, got[id], w)
		}
	}

	if err := setApproval(p, "demo", manifestHash([]byte(good))); err != nil {
		t.Fatal(err)
	}

	if s := states()["demo"]; s != stateReady {
		t.Errorf("after approval: %s", s)
	}

	installConnector(t, p, "demo", `{"id":"demo","name":"Demo 2"}`)

	if s := states()["demo"]; s != stateChanged {
		t.Errorf("after change: %s", s)
	}
}

func TestAddCommand(t *testing.T) {
	p := testPaths(t)
	src := filepath.Join(t.TempDir(), "connector.json")

	data, _ := os.ReadFile(filepath.Join("demo", "home", ".config", "mcp-settings", "connectors", "system", manifestName))
	os.WriteFile(src, data, 0o644)

	var out strings.Builder
	if code := run([]string{"add", src}, &out, &out, p); code != 0 {
		t.Fatalf("add failed: %s", out.String())
	}

	if !strings.Contains(out.String(), "System (system) added") || !strings.Contains(out.String(), "service mcp-settings is not installed") {
		t.Errorf("output: %s", out.String())
	}

	info, err := os.Stat(filepath.Join(p.Connectors, "system", manifestName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("installed file: %v %v", info, err)
	}

	out.Reset()
	run([]string{"approve", "system"}, &out, &out, p)
	out.Reset()
	run([]string{"check"}, &out, &out, p)

	if !strings.Contains(out.String(), "system     ready") || !strings.Contains(out.String(), "no password yet") {
		t.Errorf("check: %s", out.String())
	}

	out.Reset()
	bad := filepath.Join(t.TempDir(), "connector.json")
	os.WriteFile(bad, []byte(`{"id":"x","name":"X","actions":[{"id":"a","label":"A","category":"status","command":["/bin/sh"]}]}`), 0o644)

	if code := run([]string{"add", bad}, &out, &out, p); code == 0 {
		t.Error("bad connector added")
	}
}
