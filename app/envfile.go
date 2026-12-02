package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Settings files are KEY=value files that the connectors' start scripts load
// with sh (". file"). The app never runs them: it reads a safe subset of sh
// syntax and only writes values it can write back unambiguously.

var keyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var assignRe = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)

// envValue is one setting as found in a file.
type envValue struct {
	Value   string
	Complex bool // uses sh features (like $VAR) the app can't show or edit
}

// envFile is a settings file as read from disk.
type envFile struct {
	Path    string
	Exists  bool
	Data    []byte
	Version string // hash of the content, to notice edits made elsewhere
	Values  map[string]envValue
}

func readEnvFile(path string) (*envFile, error) {
	f := &envFile{Path: path, Values: map[string]envValue{}}

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		f.Version = version(nil)

		return f, nil
	}

	if err != nil {
		return nil, err
	}

	f.Exists = true
	f.Data = data
	f.Version = version(data)

	for _, line := range strings.Split(string(data), "\n") {
		m := assignRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}

		v, ok := parseShellWord(m[2])
		f.Values[m[1]] = envValue{Value: v, Complex: !ok} // the last definition wins, as in sh
	}

	return f, nil
}

func version(data []byte) string {
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

// parseShellWord reads the value part of KEY=value: quoted or unquoted parts
// without spaces, then optional spaces and a "# comment". ok is false when
// the value uses expansion ($, `) or anything else the app doesn't handle.
func parseShellWord(s string) (string, bool) {
	var b strings.Builder

	i := 0
	for i < len(s) {
		c := s[i]

		switch {
		case c == '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return "", false
			}

			b.WriteString(s[i+1 : i+1+end])
			i += end + 2
		case c == '"':
			i++

			closed := false
			for i < len(s) {
				c = s[i]
				if c == '"' {
					closed = true
					i++

					break
				}

				if c == '$' || c == '`' {
					return "", false
				}

				if c == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0 {
					b.WriteByte(s[i+1])
					i += 2

					continue
				}

				b.WriteByte(c)
				i++
			}

			if !closed {
				return "", false
			}
		case c == ' ' || c == '\t':
			rest := strings.TrimLeft(s[i:], " \t")
			if rest == "" || rest[0] == '#' || rest == "\r" {
				return b.String(), true
			}

			return "", false // a second word: sh would treat it as a command
		case c == '\r' && i == len(s)-1:
			i++
		case c == '$' || c == '`' || c == ';' || c == '&' || c == '|' || c == '<' || c == '>' || c == '(' || c == ')':
			return "", false
		case c == '\\':
			if i+1 >= len(s) {
				return "", false
			}

			b.WriteByte(s[i+1])
			i += 2
		default:
			b.WriteByte(c)
			i++
		}
	}

	return b.String(), true
}

// checkWritable reports why a value can't be stored. Values are written as
// KEY="value", which sh and the connectors' own simple readers both read
// back unchanged as long as these characters are left out.
func checkWritable(v string) error {
	for _, r := range v {
		switch {
		case r == '\n' || r == '\r':
			return errors.New("line breaks are not allowed")
		case r < 0x20 || r == 0x7f:
			return errors.New("control characters are not allowed")
		case strings.ContainsRune("\"\\$`", r):
			return fmt.Errorf("the character %q is not allowed", r)
		}
	}

	return nil
}

// updated returns the file content with the given keys set. Every other
// line stays exactly as it was; a key's last definition is replaced, and
// keys not in the file yet are added at the end.
func (f *envFile) updated(values map[string]string) ([]byte, error) {
	lines := strings.Split(string(f.Data), "\n")
	last := map[string]int{}

	for i, line := range lines {
		if m := assignRe.FindStringSubmatch(line); m != nil {
			last[m[1]] = i
		}
	}

	keys := sortedKeys(values)

	var added []string

	for _, k := range keys {
		v := values[k]
		if !keyRe.MatchString(k) {
			return nil, fmt.Errorf("invalid setting name %q", k)
		}

		if err := checkWritable(v); err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}

		line := k + `="` + v + `"`
		if i, ok := last[k]; ok {
			lines[i] = line
		} else {
			added = append(added, line)
		}
	}

	out := strings.Join(lines, "\n")
	if len(added) > 0 {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}

		out += strings.Join(added, "\n") + "\n"
	}

	return []byte(out), nil
}

// writeFileAtomic replaces path with data: written to a temporary file in
// the same folder, flushed, then renamed over the old file, so a crash never
// leaves half a file. The file is private (0600). The old content is kept as
// path.bak.
func writeFileAtomic(path string, data []byte, old []byte, hadOld bool) error {
	dir := filepath.Dir(path)

	if hadOld {
		if err := writeTemp(dir, path+".bak", old); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
	}

	return writeTemp(dir, path, data)
}

func writeTemp(dir, path string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}

	name := tmp.Name()
	defer os.Remove(name)

	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()

		return err
	}

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()

		return err
	}

	if err := tmp.Sync(); err != nil {
		tmp.Close()

		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(name, path)
}
