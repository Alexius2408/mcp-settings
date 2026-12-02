package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// listenOf is the address the app listens on. The installer writes it to
// ~/.config/mcp-settings/listen (for example 127.0.0.1:8765), so commands
// like set-password show the right URL too.
func listenOf(p Paths) string {
	data, err := os.ReadFile(filepath.Join(p.Config, "listen"))
	if err != nil {
		return fallbackListen
	}

	addr := strings.TrimSpace(string(data))

	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" || (host != "127.0.0.1" && host != "localhost") {
		return fallbackListen
	}

	return addr
}

// checkShowIf: show_if paths must start with ~/ and stay in the home folder.
func checkShowIf(a Action) error {
	if a.ShowIfExists != "" && a.ShowIfMissing != "" {
		return errors.New("use show_if_exists or show_if_missing, not both")
	}

	for _, path := range []string{a.ShowIfExists, a.ShowIfMissing} {
		if path == "" {
			continue
		}

		if !strings.HasPrefix(path, "~/") || strings.Contains(path, "..") {
			return errors.New(`show_if paths must start with "~/" and must not contain ".."`)
		}
	}

	return nil
}

// visible says whether a button should be shown right now.
func (p Paths) visible(a Action) bool {
	exists := func(path string) bool {
		_, err := os.Stat(p.expand(path))

		return err == nil
	}

	switch {
	case a.ShowIfExists != "":
		return exists(a.ShowIfExists)
	case a.ShowIfMissing != "":
		return !exists(a.ShowIfMissing)
	}

	return true
}
