package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
)

// A connector is described by one file, connector.json, in its own folder
// under ~/.config/mcp-settings/connectors/<id>/. The file says which
// services belong to it, which settings the app may show and change, and
// which fixed commands its buttons run.

const manifestName = "connector.json"

const maxManifestSize = 64 << 10

type Manifest struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Short       string    `json:"short,omitempty"`
	Order       int       `json:"order,omitempty"` // place in the list, 1-999, lower first; default 500
	Description string    `json:"description,omitempty"`
	Services    []Service `json:"services,omitempty"`
	Settings    []Group   `json:"settings,omitempty"`
	Actions     []Action  `json:"actions,omitempty"`
}

type Service struct {
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	// Self marks the settings app's own service: it can be restarted but
	// not stopped, since that would close the app.
	Self bool `json:"self,omitempty"`
}

type Group struct {
	Title   string   `json:"title"`
	File    string   `json:"file"`
	Restart []string `json:"restart,omitempty"`
	Fields  []Field  `json:"fields"`
}

type Field struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Type        string   `json:"type"`
	Help        string   `json:"help,omitempty"`
	Options     []string `json:"options,omitempty"`
	Min         *int     `json:"min,omitempty"`
	Max         *int     `json:"max,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Required    bool     `json:"required,omitempty"`
	ReadOnly    bool     `json:"readonly,omitempty"`
	Security    bool     `json:"security,omitempty"` // changing it asks for the password again
	Placeholder string   `json:"placeholder,omitempty"`
	Choices     string   `json:"choices,omitempty"` // list: file of names to search (see choices.go)
}

type Action struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Help     string   `json:"help,omitempty"`
	Category string   `json:"category"` // "status" or "security"
	Command  []string `json:"command"`
	Confirm  bool     `json:"confirm,omitempty"` // asks for the password first
	Timeout  int      `json:"timeout,omitempty"` // seconds
	// Inputs are whole numbers the user types when pressing the button. Each
	// one is appended to the command as its own argument, in this order.
	Inputs []ActionInput `json:"inputs,omitempty"`
	// ShowIfExists / ShowIfMissing hide the button unless a file under ~/
	// exists (or is missing), e.g. an "Install Shizuku" button that only
	// shows while ~/bin/rish is missing.
	ShowIfExists  string `json:"show_if_exists,omitempty"`
	ShowIfMissing string `json:"show_if_missing,omitempty"`
}

type ActionInput struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Min      int    `json:"min"`
	Max      int    `json:"max"`
	Default  int    `json:"default,omitempty"`
	Remember bool   `json:"remember,omitempty"` // prefill with the last value used
}

var inputRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,15}$`)

const maxActionInputs = 4

var (
	idRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	serviceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	actionRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

var fieldTypes = []string{"string", "text", "int", "bool", "enum", "secret", "list"}

var categories = []string{"status", "security"}

const maxActionTimeout = 3600

// parseManifest checks a connector file strictly: unknown fields, unknown
// types and anything outside the allowed folders make it invalid.
func parseManifest(p Paths, data []byte) (*Manifest, error) {
	if len(data) > maxManifestSize {
		return nil, errors.New("file is larger than 64 KiB")
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("not a valid connector file: %w", err)
	}

	if dec.More() {
		return nil, errors.New("not a valid connector file: extra data after the end")
	}

	if err := m.validate(p); err != nil {
		return nil, err
	}

	return &m, nil
}

func (m *Manifest) validate(p Paths) error {
	if !idRe.MatchString(m.ID) {
		return fmt.Errorf("id %q: use 1-32 lowercase letters, digits and dashes", m.ID)
	}

	if strings.TrimSpace(m.Name) == "" || len(m.Name) > 40 {
		return errors.New("name: 1-40 characters")
	}

	if len([]rune(m.Short)) > 3 {
		return errors.New("short: at most 3 characters")
	}

	if m.Order < 0 || m.Order > 999 {
		return errors.New("order: 1-999")
	}

	services := map[string]bool{}

	for _, s := range m.Services {
		if !serviceRe.MatchString(s.Name) {
			return fmt.Errorf("service %q: invalid name", s.Name)
		}

		if services[s.Name] {
			return fmt.Errorf("service %q listed twice", s.Name)
		}

		services[s.Name] = true
	}

	keys := map[string]bool{}

	for gi, g := range m.Settings {
		if strings.TrimSpace(g.Title) == "" {
			return fmt.Errorf("settings group %d: title missing", gi+1)
		}

		if _, err := m.settingsFile(p, g); err != nil {
			return fmt.Errorf("settings group %q: %w", g.Title, err)
		}

		for _, r := range g.Restart {
			if !services[r] {
				return fmt.Errorf("settings group %q: restarts %q, which is not one of the connector's services", g.Title, r)
			}
		}

		if len(g.Fields) == 0 {
			return fmt.Errorf("settings group %q: no fields", g.Title)
		}

		for _, f := range g.Fields {
			if f.Choices != "" {
				if _, err := m.choicesFile(p, f); err != nil {
					return fmt.Errorf("setting %q: %w", f.Key, err)
				}
			}

			if err := f.validate(); err != nil {
				return fmt.Errorf("setting %q: %w", f.Key, err)
			}

			id := g.File + "\x00" + f.Key
			if keys[id] {
				return fmt.Errorf("setting %q listed twice for the same file", f.Key)
			}

			keys[id] = true
		}
	}

	actions := map[string]bool{}

	for _, a := range m.Actions {
		if !actionRe.MatchString(a.ID) {
			return fmt.Errorf("action %q: use lowercase letters, digits and dashes", a.ID)
		}

		if actions[a.ID] {
			return fmt.Errorf("action %q listed twice", a.ID)
		}

		actions[a.ID] = true

		if strings.TrimSpace(a.Label) == "" {
			return fmt.Errorf("action %q: label missing", a.ID)
		}

		if !slices.Contains(categories, a.Category) {
			return fmt.Errorf("action %q: category must be one of %s", a.ID, strings.Join(categories, ", "))
		}

		if _, err := m.command(p, a); err != nil {
			return fmt.Errorf("action %q: %w", a.ID, err)
		}

		if a.Timeout < 0 || a.Timeout > maxActionTimeout {
			return fmt.Errorf("action %q: timeout must be 0-%d seconds", a.ID, maxActionTimeout)
		}

		if err := checkShowIf(a); err != nil {
			return fmt.Errorf("action %q: %w", a.ID, err)
		}

		if len(a.Inputs) > maxActionInputs {
			return fmt.Errorf("action %q: at most %d inputs", a.ID, maxActionInputs)
		}

		if len(a.Command)+len(a.Inputs) > 16 {
			return fmt.Errorf("action %q: command and inputs together need at most 15 arguments", a.ID)
		}

		names := map[string]bool{}

		for _, in := range a.Inputs {
			if !inputRe.MatchString(in.Name) {
				return fmt.Errorf("action %q: input name %q: use lowercase letters, digits and _", a.ID, in.Name)
			}

			if names[in.Name] {
				return fmt.Errorf("action %q: input %q listed twice", a.ID, in.Name)
			}

			names[in.Name] = true

			if strings.TrimSpace(in.Label) == "" {
				return fmt.Errorf("action %q: input %q: label missing", a.ID, in.Name)
			}

			if in.Min > in.Max {
				return fmt.Errorf("action %q: input %q: min is larger than max", a.ID, in.Name)
			}

			if in.Default < in.Min || in.Default > in.Max {
				return fmt.Errorf("action %q: input %q: default must be between min and max", a.ID, in.Name)
			}
		}
	}

	return nil
}

func (f Field) validate() error {
	if !keyRe.MatchString(f.Key) {
		return errors.New("invalid name")
	}

	if strings.TrimSpace(f.Label) == "" {
		return errors.New("label missing")
	}

	if !slices.Contains(fieldTypes, f.Type) {
		return fmt.Errorf("type must be one of %s", strings.Join(fieldTypes, ", "))
	}

	if (f.Type == "enum") != (len(f.Options) > 0) {
		return errors.New("options are needed for, and only for, type enum")
	}

	for _, o := range f.Options {
		if err := checkWritable(o); err != nil {
			return fmt.Errorf("option %q: %w", o, err)
		}
	}

	if (f.Min != nil || f.Max != nil) && f.Type != "int" {
		return errors.New("min and max are only for type int")
	}

	if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
		return errors.New("min is larger than max")
	}

	if f.Choices != "" && f.Type != "list" {
		return errors.New("choices are only for type list")
	}

	if f.Pattern != "" {
		if f.Type != "string" && f.Type != "list" {
			return errors.New("pattern is only for types string and list")
		}

		if _, err := regexp.Compile("^(?:" + f.Pattern + ")$"); err != nil {
			return fmt.Errorf("pattern: %w", err)
		}
	}

	return nil
}

// settingsFile resolves a group's file. It must lie in ~/.config, also after
// following links.
func (m *Manifest) settingsFile(p Paths, g Group) (string, error) {
	if !strings.HasPrefix(g.File, "~/") {
		return "", errors.New(`file must start with "~/.config/"`)
	}

	path := filepath.Clean(p.expand(g.File))
	cfg := filepath.Join(p.Home, ".config")

	if !within(path, cfg) {
		return "", errors.New("file must be inside ~/.config")
	}

	if within(path, p.Config) || path == p.Config {
		return "", errors.New("file must not be one of the settings app's own files")
	}

	realCfg, err := filepath.EvalSymlinks(cfg)
	if err != nil {
		return "", errors.New("~/.config is missing")
	}

	if real := resolveExisting(path); real != realCfg && !within(real, realCfg) {
		return "", errors.New("file links to a place outside ~/.config")
	}

	return path, nil
}

// resolveExisting follows links in the part of path that exists already, so
// a link to another folder is caught even when the file is not there yet.
func resolveExisting(path string) string {
	rest := ""

	for dir := path; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}

		if dir == filepath.Dir(dir) {
			return path
		}

		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

// command resolves an action's command. The program must be in Termux's
// bin folder or ~/bin; arguments are fixed and never pass through a shell.
func (m *Manifest) command(p Paths, a Action) ([]string, error) {
	if len(a.Command) == 0 || len(a.Command) > 16 {
		return nil, errors.New("command needs a program and at most 15 arguments")
	}

	prog := filepath.Clean(p.expand(a.Command[0]))

	allowed := false
	for _, dir := range []string{filepath.Join(p.Prefix, "bin"), filepath.Join(p.Home, "bin"), filepath.Join(p.Home, ".local", "bin")} {
		if filepath.Dir(prog) == dir {
			allowed = true
		}
	}

	if !allowed {
		return nil, errors.New("the program must be directly in $PREFIX/bin, ~/bin or ~/.local/bin")
	}

	args := []string{prog}

	for _, arg := range a.Command[1:] {
		if strings.ContainsFunc(arg, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return nil, errors.New("arguments must not contain control characters")
		}

		args = append(args, p.expand(arg))
	}

	return args, nil
}

func (m *Manifest) service(name string) (Service, bool) {
	for _, s := range m.Services {
		if s.Name == name {
			return s, true
		}
	}

	return Service{}, false
}

func (m *Manifest) action(id string) (Action, bool) {
	for _, a := range m.Actions {
		if a.ID == id {
			return a, true
		}
	}

	return Action{}, false
}

// Connector states.
const (
	stateReady   = "ready"   // approved and unchanged
	stateNew     = "new"     // never approved
	stateChanged = "changed" // file changed since it was approved
	stateBroken  = "broken"  // can't be used
)

type Connector struct {
	ID       string
	Dir      string
	State    string
	Error    string
	Hash     string
	Manifest *Manifest
}

// loadConnectors reads every connector folder. A folder with a problem is
// listed as broken with the reason, never used half-way.
func loadConnectors(p Paths) ([]*Connector, error) {
	entries, err := os.ReadDir(p.Connectors)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	approved, err := loadApprovals(p)
	if err != nil {
		return nil, err
	}

	var out []*Connector

	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}

		c := &Connector{ID: e.Name(), Dir: filepath.Join(p.Connectors, e.Name())}
		out = append(out, c)

		data, err := readTrusted(c.Dir, true)
		if err == nil {
			data, err = readTrusted(filepath.Join(c.Dir, manifestName), false)
		}

		if err != nil {
			c.State, c.Error = stateBroken, err.Error()

			continue
		}

		c.Hash = manifestHash(data)

		m, err := parseManifest(p, data)
		if err != nil {
			c.State, c.Error = stateBroken, err.Error()

			continue
		}

		if m.ID != c.ID {
			c.State, c.Error = stateBroken, fmt.Sprintf("the folder is called %q but the file says id %q", c.ID, m.ID)

			continue
		}

		c.Manifest = m

		switch approved[c.ID] {
		case c.Hash:
			c.State = stateReady
		case "":
			c.State = stateNew
		default:
			c.State = stateChanged
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if a, b := out[i].order(), out[j].order(); a != b {
			return a < b
		}

		return strings.ToLower(out[i].name()) < strings.ToLower(out[j].name())
	})

	return out, nil
}

func (c *Connector) order() int {
	if c.Manifest != nil && c.Manifest.Order > 0 {
		return c.Manifest.Order
	}

	return 500
}

func (c *Connector) name() string {
	if c.Manifest != nil {
		return c.Manifest.Name
	}

	return c.ID
}

func manifestHash(data []byte) string {
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

// readTrusted only accepts a real file or folder (no link) that belongs to
// this user and that nobody else may change.
func readTrusted(path string, dir bool) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && !dir {
			return nil, fmt.Errorf("%s is missing", filepath.Base(path))
		}

		return nil, err
	}

	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a link; only real files are accepted", filepath.Base(path))
	}

	if dir != info.IsDir() {
		return nil, fmt.Errorf("%s has the wrong type", filepath.Base(path))
	}

	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("%s belongs to another user", filepath.Base(path))
	}

	if info.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("%s can be changed by other users (fix: chmod go-w)", filepath.Base(path))
	}

	if dir {
		return nil, nil
	}

	if info.Size() > maxManifestSize {
		return nil, fmt.Errorf("%s is larger than 64 KiB", filepath.Base(path))
	}

	return os.ReadFile(path)
}

// Approvals: connector id -> hash of the approved file.

func approvalsPath(p Paths) string { return filepath.Join(p.Config, "approved.json") }

func loadApprovals(p Paths) (map[string]string, error) {
	data, err := os.ReadFile(approvalsPath(p))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}

	if err != nil {
		return nil, err
	}

	m := map[string]string{}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("approved.json: %w", err)
	}

	return m, nil
}

func setApproval(p Paths, id, hash string) error {
	m, err := loadApprovals(p)
	if err != nil {
		return err
	}

	m[id] = hash

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}

	if err := os.MkdirAll(p.Config, 0o700); err != nil {
		return err
	}

	return writeTemp(p.Config, approvalsPath(p), append(data, '\n'))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}
