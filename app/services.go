package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Services are runit services from termux-services, controlled with sv.

type ServiceStatus struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	State    string `json:"state"` // run, down, finish, missing, unknown
	PID      int    `json:"pid,omitempty"`
	Seconds  int    `json:"seconds,omitempty"`
	Disabled bool   `json:"disabled"` // has a "down" file: doesn't start by itself
	Self     bool   `json:"self,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

var svStatusRe = regexp.MustCompile(`^(run|down|finish): [^:]+: (?:\(pid (\d+)\) )?(\d+)s`)

func (p Paths) svBinary() string { return filepath.Join(p.Prefix, "bin", "sv") }

// runSV runs sv with a fixed argument list, an absolute service folder and
// a timeout. Nothing from a request reaches a shell.
func (p Paths) runSV(ctx context.Context, op, service string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, p.svBinary(), op, filepath.Join(p.SVDir, service))
	cmd.Env = p.commandEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

	out, err := cmd.CombinedOutput()

	return strings.TrimSpace(string(out)), err
}

func (p Paths) status(ctx context.Context, s Service) ServiceStatus {
	st := ServiceStatus{Name: s.Name, Label: s.Label, Self: s.Self, State: "unknown"}
	if st.Label == "" {
		st.Label = s.Name
	}

	if p.Demo {
		st.State, st.PID, st.Seconds = "run", 4242, 3*86400+5*3600+17*60

		return st
	}

	dir := filepath.Join(p.SVDir, s.Name)
	if _, err := os.Stat(filepath.Join(dir, "run")); err != nil {
		st.State = "missing"
		st.Detail = "not installed"

		return st
	}

	if _, err := os.Stat(filepath.Join(dir, "down")); err == nil {
		st.Disabled = true
	}

	out, err := p.runSV(ctx, "status", s.Name)
	if m := svStatusRe.FindStringSubmatch(out); m != nil {
		st.State = m[1]
		st.PID, _ = strconv.Atoi(m[2])
		st.Seconds, _ = strconv.Atoi(m[3])

		return st
	}

	st.Detail = firstLine(out)
	if st.Detail == "" && err != nil {
		st.Detail = err.Error()
	}

	return st
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 200 {
		s = s[:200]
	}

	return s
}

// control starts, stops or restarts a service.
func (p Paths) control(ctx context.Context, s Service, op string) error {
	svOp := map[string]string{"start": "up", "stop": "down", "restart": "restart"}[op]
	if svOp == "" {
		return fmt.Errorf("unknown operation %q", op)
	}

	if s.Self && op == "stop" {
		return errors.New("the settings app can't stop itself; use restart")
	}

	if p.Demo {
		return nil
	}

	if _, err := os.Stat(filepath.Join(p.SVDir, s.Name, "run")); err != nil {
		return fmt.Errorf("service %s is not installed", s.Name)
	}

	out, err := p.runSV(ctx, svOp, s.Name)
	if err != nil {
		if out == "" {
			out = err.Error()
		}

		return fmt.Errorf("sv %s %s: %s", svOp, s.Name, firstLine(out))
	}

	return nil
}

// tailLog returns the last lines of a service's log.
func (p Paths) tailLog(service string, lines int) ([]string, error) {
	path := filepath.Join(p.LogDir, service, "current")

	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}

	if err != nil {
		return nil, err
	}
	defer f.Close()

	const window = 256 << 10

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	start := max(info.Size()-window, 0)

	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}

	data, err := io.ReadAll(io.LimitReader(f, window))
	if err != nil {
		return nil, err
	}

	if start > 0 { // drop the partial first line
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}

	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(all) == 1 && all[0] == "" {
		return []string{}, nil
	}

	if len(all) > lines {
		all = all[len(all)-lines:]
	}

	return all, nil
}

// redactor hides secret values in log lines and command output.
type redactor []string

func (r redactor) apply(s string) string {
	for _, secret := range r {
		s = strings.ReplaceAll(s, secret, "•••")
	}

	return s
}

// secretsOf collects the values of the connector's secret settings, and of
// any setting in its files whose name sounds secret.
func (p Paths) secretsOf(m *Manifest) redactor {
	var r redactor

	seen := map[string]bool{}

	for _, g := range m.Settings {
		path, err := m.settingsFile(p, g)
		if err != nil {
			continue
		}

		f, err := readEnvFile(path)
		if err != nil {
			continue
		}

		secretKeys := map[string]bool{}

		for _, fl := range g.Fields {
			if fl.Type == "secret" {
				secretKeys[fl.Key] = true
			}
		}

		for k, v := range f.Values {
			upper := strings.ToUpper(k)
			if secretKeys[k] || strings.Contains(upper, "TOKEN") || strings.Contains(upper, "SECRET") ||
				strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "KEY") {
				if len(v.Value) >= 6 && !seen[v.Value] {
					seen[v.Value] = true
					r = append(r, v.Value)
				}
			}
		}
	}

	return r
}
