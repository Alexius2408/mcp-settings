package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Updates. Every installer registers what it installed with
//
//	mcp-settings register <file>
//
// which saves {"name","title","repo","version"} in
// ~/.config/mcp-settings/installed/<name>.json. "update check" asks GitHub
// for the newest release of each one; "update install" downloads that
// release's install.sh and runs it with --update. The installer keeps your
// answers (ports, URL, ...), swaps the programs and switches back to the old
// ones if the new ones don't start.

type Installed struct {
	Name    string `json:"name"`    // e.g. phone-mcp (or phone-mcp-test)
	Title   string `json:"title"`   // e.g. Phone MCP
	Repo    string `json:"repo"`    // owner/name on GitHub
	Version string `json:"version"` // e.g. 1.0.0
}

var (
	nameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	repoRe    = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)
	versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)
)

func installedDir(p Paths) string { return filepath.Join(p.Config, "installed") }

func (in Installed) validate() error {
	switch {
	case !nameRe.MatchString(in.Name):
		return errors.New("name: lowercase letters, digits and dashes")
	case strings.TrimSpace(in.Title) == "" || len(in.Title) > 40:
		return errors.New("title: 1-40 characters")
	case !repoRe.MatchString(in.Repo):
		return errors.New("repo must look like owner/name")
	case !versionRe.MatchString(in.Version):
		return errors.New("version must look like 1.2.3")
	}

	return nil
}

func cmdRegister(args []string, stdout io.Writer, p Paths) error {
	if len(args) != 1 {
		return errors.New("usage: mcp-settings register <file.json>")
	}

	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var in Installed
	if err := dec.Decode(&in); err != nil {
		return fmt.Errorf("not a valid file: %w", err)
	}

	in.Version = strings.TrimPrefix(in.Version, "v")

	if err := in.validate(); err != nil {
		return err
	}

	dir := installedDir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	out, _ := json.MarshalIndent(in, "", "  ")
	if err := writeTemp(dir, filepath.Join(dir, in.Name+".json"), append(out, '\n')); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "%s %s registered for updates.\n", in.Title, in.Version)

	return nil
}

func loadInstalled(p Paths) ([]Installed, error) {
	entries, err := os.ReadDir(installedDir(p))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var out []Installed

	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}

		data, err := os.ReadFile(filepath.Join(installedDir(p), e.Name()))
		if err != nil {
			continue
		}

		var in Installed
		if json.Unmarshal(data, &in) != nil || in.validate() != nil {
			continue
		}

		out = append(out, in)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// newer reports whether version a is higher than b (both like 1.2.3).
func newer(a, b string) bool {
	pa, pb := versionRe.FindStringSubmatch(a), versionRe.FindStringSubmatch(b)
	if pa == nil || pb == nil {
		return false
	}

	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])

		if x != y {
			return x > y
		}
	}

	return false
}

// github talks to api.github.com. A token in
// ~/.config/mcp-settings/github-token is only needed while a repo is private.
type github struct {
	base   string
	token  string
	client *http.Client
}

func newGitHub(p Paths) *github {
	g := &github{base: "https://api.github.com", client: &http.Client{Timeout: 30 * time.Second}}

	if b := os.Getenv("MCP_SETTINGS_GITHUB_API"); b != "" { // tests
		g.base = b
	}

	if data, err := os.ReadFile(filepath.Join(p.Config, "github-token")); err == nil {
		g.token = strings.TrimSpace(string(data))
	}

	return g
}

func (g *github) get(ctx context.Context, path, accept string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+path, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "mcp-settings/"+appVersion)

	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	}

	return body, nil
}

func (g *github) latest(ctx context.Context, repo string) (string, error) {
	body, err := g.get(ctx, "/repos/"+repo+"/releases/latest", "application/vnd.github+json")
	if err != nil {
		return "", err
	}

	var rel struct {
		Tag string `json:"tag_name"`
	}

	if err := json.Unmarshal(body, &rel); err != nil {
		return "", err
	}

	v := strings.TrimPrefix(rel.Tag, "v")
	if !versionRe.MatchString(v) {
		return "", fmt.Errorf("unexpected release name %q", rel.Tag)
	}

	return v, nil
}

type updateInfo struct {
	Installed
	Latest string
	Err    error
}

func checkAll(ctx context.Context, p Paths, g *github) ([]updateInfo, error) {
	list, err := loadInstalled(p)
	if err != nil {
		return nil, err
	}

	out := make([]updateInfo, 0, len(list))

	for _, in := range list {
		v, err := g.latest(ctx, in.Repo)
		out = append(out, updateInfo{Installed: in, Latest: v, Err: err})
	}

	return out, nil
}

func cmdUpdate(args []string, stdout io.Writer, p Paths) error {
	sub := "check"
	if len(args) > 0 {
		sub = args[0]
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	g := newGitHub(p)

	switch sub {
	case "list":
		list, err := loadInstalled(p)
		if err != nil {
			return err
		}

		if len(list) == 0 {
			fmt.Fprintln(stdout, "Nothing installed yet.")
		}

		for _, in := range list {
			fmt.Fprintf(stdout, "%-20s %-8s %s\n", in.Name, in.Version, in.Repo)
		}

		return nil

	case "check", "notify":
		infos, err := checkAll(ctx, p, g)
		if err != nil {
			return err
		}

		if len(infos) == 0 {
			fmt.Fprintln(stdout, "Nothing installed yet.")

			return nil
		}

		var ready []string

		for _, u := range infos {
			switch {
			case u.Err != nil:
				fmt.Fprintf(stdout, "%-18s %s – couldn't check: %v\n", u.Title, u.Version, u.Err)
			case newer(u.Latest, u.Version):
				fmt.Fprintf(stdout, "%-18s %s → %s is out\n", u.Title, u.Version, u.Latest)
				ready = append(ready, u.Title+" "+u.Latest)
			default:
				fmt.Fprintf(stdout, "%-18s %s – up to date\n", u.Title, u.Version)
			}
		}

		if len(ready) > 0 {
			fmt.Fprintln(stdout, "\nInstall with the button \"Install updates\" or: ~/bin/mcp-settings update install all")
		}

		if sub == "notify" {
			notifyUpdates(p, ready)
		}

		return nil

	case "install":
		want := "all"
		if len(args) > 1 {
			want = args[1]
		}

		return installUpdates(ctx, p, g, want, stdout)
	}

	return errors.New("usage: mcp-settings update [check|list|install [name|all]]")
}

func installUpdates(ctx context.Context, p Paths, g *github, want string, stdout io.Writer) error {
	infos, err := checkAll(ctx, p, g)
	if err != nil {
		return err
	}

	found, failed, done := false, 0, 0

	for _, u := range infos {
		if want != "all" && want != u.Name {
			continue
		}

		found = true

		if u.Err != nil {
			fmt.Fprintf(stdout, "%s: couldn't check (%v)\n", u.Title, u.Err)
			failed++

			continue
		}

		if !newer(u.Latest, u.Version) {
			fmt.Fprintf(stdout, "%s %s is up to date.\n", u.Title, u.Version)

			continue
		}

		fmt.Fprintf(stdout, "\n== %s %s → %s\n", u.Title, u.Version, u.Latest)

		if err := runInstaller(ctx, p, g, u.Installed, u.Latest, stdout); err != nil {
			fmt.Fprintf(stdout, "%s: update failed: %v\nThe old version keeps running.\n", u.Title, err)
			failed++

			continue
		}

		done++
	}

	if !found {
		return fmt.Errorf("nothing called %q is installed (see: mcp-settings update list)", want)
	}

	if failed > 0 {
		return fmt.Errorf("%d update(s) failed", failed)
	}

	if done > 0 {
		fmt.Fprintln(stdout, "\nUPDATE-OK")
	}

	return nil
}

// runInstaller downloads install.sh of the new release and runs it with
// --update. The installer reads the answers saved at install time.
func runInstaller(ctx context.Context, p Paths, g *github, in Installed, version string, stdout io.Writer) error {
	script, err := g.get(ctx, "/repos/"+in.Repo+"/contents/install.sh?ref=v"+version, "application/vnd.github.raw")
	if err != nil {
		return fmt.Errorf("downloading install.sh: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Join(p.Prefix, "tmp"), "mcp-update-*.sh")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(script); err != nil {
		tmp.Close()

		return err
	}

	tmp.Close()

	cmd := exec.CommandContext(ctx, filepath.Join(p.Prefix, "bin", "bash"), tmp.Name(), "--update", "--name", in.Name, "--version", version)
	cmd.Env = append(p.commandEnv(), "AMCP_NONINTERACTIVE=1")
	cmd.Stdout = stdout
	cmd.Stderr = stdout

	return cmd.Run()
}

// notifyUpdates shows one Termux notification for new versions. The same
// list is shown again after a week at the latest.
func notifyUpdates(p Paths, ready []string) {
	if len(ready) == 0 {
		return
	}

	key := strings.Join(ready, ", ")
	mark := filepath.Join(p.State, "update-notified")

	if data, err := os.ReadFile(mark); err == nil && string(data) == key {
		if info, err := os.Stat(mark); err == nil && time.Since(info.ModTime()) < 7*24*time.Hour {
			return
		}
	}

	bin := filepath.Join(p.Prefix, "bin", "termux-notification")
	if _, err := os.Stat(bin); err != nil {
		return
	}

	self, err := os.Executable()
	if err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, "--id", "mcp-update", "--title", "Update available",
		"--content", key+". Tap Install, or use the settings app.",
		"--button1", "Install", "--button1-action", self+" update install all > "+filepath.Join(p.State, "update.log")+" 2>&1")
	cmd.Env = p.commandEnv()

	if err := cmd.Run(); err != nil {
		slog.Warn("update notification failed", "err", err)

		return
	}

	os.MkdirAll(p.State, 0o700)
	os.WriteFile(mark, []byte(key), 0o600)
}

// dailyUpdateCheck runs inside "serve": once shortly after start, then every
// day. It only looks and notifies; it never installs by itself.
func dailyUpdateCheck(ctx context.Context, p Paths) {
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		infos, err := checkAll(cctx, p, newGitHub(p))
		cancel()

		if err == nil {
			var ready []string

			for _, u := range infos {
				if u.Err == nil && newer(u.Latest, u.Version) {
					ready = append(ready, u.Title+" "+u.Latest)
				}
			}

			notifyUpdates(p, ready)
		}

		timer.Reset(24 * time.Hour)
	}
}
