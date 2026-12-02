package main

import (
	"strings"
	"testing"
)

const inputsManifest = `{
  "id": "auto", "name": "Auto",
  "actions": [
    {"id": "start", "label": "Start", "category": "security", "command": ["~/bin/tool", "start"], "confirm": true,
     "inputs": [
       {"name": "hours", "label": "Hours", "min": 0, "max": 999, "default": 0, "remember": true},
       {"name": "minutes", "label": "Minutes", "min": 0, "max": 59, "default": 30, "remember": true}
     ]},
    {"id": "plain", "label": "Plain", "category": "status", "command": ["~/bin/tool", "status"]}
  ]
}`

func TestActionInputs(t *testing.T) {
	p := testPaths(t)

	m, err := parseManifest(p, []byte(inputsManifest))
	if err != nil {
		t.Fatal(err)
	}

	a, _ := m.action("start")

	// defaults before anything was used
	v := inputViews(p, "auto", a)
	if len(v) != 2 || v[0].Value != 0 || v[1].Value != 30 {
		t.Fatalf("views: %+v", v)
	}

	args, err := inputArgs(a, map[string]int{"hours": 1, "minutes": 45})
	if err != nil || strings.Join(args, " ") != "1 45" {
		t.Fatalf("args %v %v", args, err)
	}

	for _, bad := range []map[string]int{
		{"hours": 1},                             // missing
		{"hours": 1, "minutes": 60},              // above max
		{"hours": -1, "minutes": 5},              // below min
		{"hours": 1, "minutes": 5, "seconds": 3}, // unknown
	} {
		if _, err := inputArgs(a, bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}

	plain, _ := m.action("plain")
	if _, err := inputArgs(plain, map[string]int{"x": 1}); err == nil {
		t.Error("inputs accepted for a button without inputs")
	}

	if args, err := inputArgs(plain, nil); err != nil || len(args) != 0 {
		t.Errorf("plain: %v %v", args, err)
	}

	// remembered values prefill next time
	if err := saveLastInputs(p, "auto", a, map[string]int{"hours": 2, "minutes": 15}); err != nil {
		t.Fatal(err)
	}

	v = inputViews(p, "auto", a)
	if v[0].Value != 2 || v[1].Value != 15 {
		t.Fatalf("remembered: %+v", v)
	}
}

func TestActionInputsValidation(t *testing.T) {
	p := testPaths(t)

	for _, bad := range []string{
		`{"name": "Bad Name", "label": "x", "min": 0, "max": 1}`,
		`{"name": "x", "label": "", "min": 0, "max": 1}`,
		`{"name": "x", "label": "x", "min": 5, "max": 1}`,
		`{"name": "x", "label": "x", "min": 1, "max": 5, "default": 9}`,
		`{"name": "x", "label": "x", "min": 0, "max": 1, "type": "text"}`,
	} {
		m := `{"id": "auto", "name": "Auto", "actions": [{"id": "a", "label": "A", "category": "status", "command": ["~/bin/tool"], "inputs": [` + bad + `]}]}`
		if _, err := parseManifest(p, []byte(m)); err == nil {
			t.Errorf("accepted input %s", bad)
		}
	}
}
