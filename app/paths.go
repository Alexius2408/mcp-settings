package main

import (
	"os"
	"path/filepath"
	"strings"
)

// Paths are the folders the app works with. In Termux they follow from
// HOME and PREFIX; tests point them at a temporary folder.
type Paths struct {
	Home       string // $HOME
	Prefix     string // $PREFIX (Termux's /usr)
	SVDir      string // runit services: $PREFIX/var/service
	LogDir     string // svlogger logs: $PREFIX/var/log/sv
	Config     string // ~/.config/mcp-settings
	State      string // ~/.local/state/mcp-settings
	Connectors string // ~/.config/mcp-settings/connectors
	Demo       bool   // "mcp-settings demo": services only pretend to run
}

const termuxPrefix = "/data/data/com.termux/files/usr"

func defaultPaths() Paths {
	home := os.Getenv("HOME")
	if home == "" {
		home = "/data/data/com.termux/files/home"
	}

	prefix := os.Getenv("PREFIX")
	if prefix == "" {
		prefix = termuxPrefix
	}

	svdir := os.Getenv("SVDIR")
	if svdir == "" {
		svdir = filepath.Join(prefix, "var", "service")
	}

	return newPaths(home, prefix, svdir)
}

func newPaths(home, prefix, svdir string) Paths {
	cfg := filepath.Join(home, ".config", "mcp-settings")

	return Paths{
		Home:       home,
		Prefix:     prefix,
		SVDir:      svdir,
		LogDir:     filepath.Join(prefix, "var", "log", "sv"),
		Config:     cfg,
		State:      filepath.Join(home, ".local", "state", "mcp-settings"),
		Connectors: filepath.Join(cfg, "connectors"),
	}
}

// expand turns a leading "~/" into the home folder and "$PREFIX/" into
// Termux's prefix folder.
func (p Paths) expand(path string) string {
	switch {
	case path == "~":
		return p.Home
	case strings.HasPrefix(path, "~/"):
		return filepath.Join(p.Home, path[2:])
	case strings.HasPrefix(path, "$PREFIX/"):
		return filepath.Join(p.Prefix, path[len("$PREFIX/"):])
	}

	return path
}

// within reports whether path lies inside dir (after cleaning both).
func within(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)

	return path != dir && strings.HasPrefix(path, dir+string(filepath.Separator))
}

// commandEnv is the environment for programs the app runs: only what they
// need, nothing from the request.
func (p Paths) commandEnv() []string {
	tmp := os.Getenv("TMPDIR")
	if tmp == "" {
		tmp = filepath.Join(p.Prefix, "tmp")
	}

	lang := os.Getenv("LANG")
	if lang == "" {
		lang = "en_US.UTF-8"
	}

	env := []string{
		"HOME=" + p.Home,
		"PREFIX=" + p.Prefix,
		"SVDIR=" + p.SVDir,
		"TMPDIR=" + tmp,
		"LANG=" + lang,
		"PATH=" + strings.Join([]string{
			filepath.Join(p.Prefix, "bin"), filepath.Join(p.Home, "bin"), "/system/bin",
		}, ":"),
	}

	return append(env, androidEnv()...)
}

// displayCommand shows a command the short way Termux users know it:
// ~/bin/x instead of /data/data/com.termux/files/home/bin/x. Arguments with
// spaces get quotes. It is only for showing, never for running.
func (p Paths) displayCommand(args []string) string {
	out := make([]string, len(args))

	for i, a := range args {
		switch {
		case a == p.Home:
			a = "~"
		case strings.HasPrefix(a, p.Home+"/"):
			a = "~" + strings.TrimPrefix(a, p.Home)
		case strings.HasPrefix(a, p.Prefix+"/"):
			a = "$PREFIX" + strings.TrimPrefix(a, p.Prefix)
		}

		if a == "" || strings.ContainsAny(a, " \t'\"") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}

		out[i] = a
	}

	return strings.Join(out, " ")
}
