// mcp-settings: one local settings app for the Claude connectors that
// run in Termux. It listens only on 127.0.0.1, needs a password, and learns
// about connectors from connector.json files.
package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// appVersion is set by the release build (-ldflags "-X main.appVersion=1.0.0").
var appVersion = "dev"

const fallbackListen = "127.0.0.1:8765"

var usage = `mcp-settings ` + appVersion + `

  mcp-settings serve            run the app (address: ~/.config/mcp-settings/listen)
  mcp-settings set-password     set your login password (hidden; logs everyone out)
  mcp-settings new-password     make a random login password and show it once
  mcp-settings add <file|dir>   add or update a connector (connector.json)
  mcp-settings approve <id>     approve a connector without the app
  mcp-settings check            list the connectors and any problems
  mcp-settings update [check|install [name|all]|list]
                                check GitHub for new versions and install them
  mcp-settings register <file>  remember an installed part for updates (used by the installers)
  mcp-settings demo [port]      show the app with made-up data (for screenshots)
  mcp-settings version          show the version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, defaultPaths()))
}

func run(args []string, stdout, stderr io.Writer, p Paths) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)

		return 2
	}

	var err error

	switch args[0] {
	case "serve":
		err = cmdServe(args[1:], p)
	case "set-password":
		err = cmdSetPassword(stdin, stdout, p)
	case "new-password":
		err = cmdNewPassword(stdout, p)
	case "add":
		err = cmdAdd(args[1:], stdout, p)
	case "approve":
		err = cmdApprove(args[1:], stdout, p)
	case "update":
		err = cmdUpdate(args[1:], stdout, p)
	case "register":
		err = cmdRegister(args[1:], stdout, p)
	case "demo":
		err = cmdDemo(args[1:], stdout)
	case "check":
		err = cmdCheck(stdout, p)
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "mcp-settings", appVersion)
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
	default:
		fmt.Fprint(stderr, usage)

		return 2
	}

	if err != nil {
		fmt.Fprintln(stderr, "error:", err)

		return 1
	}

	return 0
}

func cmdServe(args []string, p Paths) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", listenOf(p), "address to listen on (loopback only)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	s, err := newServer(p, *listen)
	if err != nil {
		return err
	}

	if _, _, err := loadAuth(p); err != nil {
		slog.Warn("no login password yet", "fix", "mcp-settings set-password")
	}

	srv := &http.Server{
		Addr:              *listen,
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	go func() {
		<-ctx.Done()

		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		srv.Shutdown(shut)
	}()

	if os.Getenv("MCP_SETTINGS_NO_UPDATE_CHECK") == "" {
		go dailyUpdateCheck(ctx, p)
	}

	slog.Info("settings app running", "address", "http://"+*listen+"/", "version", appVersion)

	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

func cmdNewPassword(stdout io.Writer, p Paths) error {
	pw, err := newPassword(p)
	if err != nil {
		return err
	}

	fmt.Fprintf(stdout, "Save this in your password manager (it is shown only now):\n\n  URL:      http://%s/\n  Username: %s\n  Password: %s\n\nEveryone who was logged in is logged out.\n", listenOf(p), loginUser, pw)

	return nil
}

// stdin is where set-password reads from; tests replace it.
var stdin io.Reader = os.Stdin

// cmdSetPassword reads the password twice without showing it on the screen
// and stores only its hash. It never prints the password.
func cmdSetPassword(in io.Reader, stdout io.Writer, p Paths) error {
	r := bufio.NewReader(in)

	fmt.Fprintln(stdout, "Type or paste your new password, then press Enter.")
	fmt.Fprintln(stdout, "Nothing is shown while you paste; that is normal.")

	first, err := readHidden(in, r, stdout, "Password: ")
	if err != nil {
		return err
	}

	if err := checkNewPassword(first); err != nil {
		return err
	}

	second, err := readHidden(in, r, stdout, "Same again: ")
	if err != nil {
		return err
	}

	if subtle.ConstantTimeCompare([]byte(first), []byte(second)) != 1 {
		return errors.New("the two entries are different; nothing was changed, try again")
	}

	if err := setPassword(p, first); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "\nPassword saved (only as a hash). Everyone who was logged in is logged out.\nLogin: URL http://%s/, username %s\n", listenOf(p), loginUser)

	return nil
}

// readHidden shows prompt and reads one line. On a terminal the typing echo
// is switched off while reading and switched back on afterwards, also on
// Ctrl+C.
func readHidden(in io.Reader, r *bufio.Reader, stdout io.Writer, prompt string) (string, error) {
	fmt.Fprint(stdout, prompt)

	if f, ok := in.(*os.File); ok {
		if restore, err := echoOff(int(f.Fd())); err == nil {
			sig := make(chan os.Signal, 1)
			done := make(chan struct{})

			signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

			go func() {
				select {
				case <-sig:
					restore()
					fmt.Fprintln(stdout)
					os.Exit(130)
				case <-done:
				}
			}()

			defer func() {
				signal.Stop(sig)
				close(done)
				restore()
				fmt.Fprintln(stdout)
			}()
		}
	}

	line, err := r.ReadString('\n')
	if err != nil && (err != io.EOF || line == "") {
		return "", errors.New("no password entered")
	}

	return strings.TrimRight(line, "\r\n"), nil
}

// cmdAdd copies a connector file into place with private permissions. A new
// or changed connector stays inactive until it's approved.
func cmdAdd(args []string, stdout io.Writer, p Paths) error {
	if len(args) != 1 {
		return errors.New("usage: mcp-settings add <connector.json or folder>")
	}

	src := args[0]
	if info, err := os.Stat(src); err == nil && info.IsDir() {
		src = filepath.Join(src, manifestName)
	}

	info, err := os.Stat(src)
	if err != nil {
		return err
	}

	if info.Size() > maxManifestSize {
		return errors.New("the file is larger than 64 KiB")
	}

	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}

	m, err := parseManifest(p, data)
	if err != nil {
		return err
	}

	dir := filepath.Join(p.Connectors, m.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	if err := os.Chmod(p.Connectors, 0o700); err != nil {
		return err
	}

	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}

	if err := writeTemp(dir, filepath.Join(dir, manifestName), data); err != nil {
		return err
	}

	approved, err := loadApprovals(p)
	if err != nil {
		return err
	}

	switch approved[m.ID] {
	case manifestHash(data):
		fmt.Fprintf(stdout, "%s (%s) is installed and already approved.\n", m.Name, m.ID)
	case "":
		fmt.Fprintf(stdout, "%s (%s) added. Approve it in the app (it shows as \"New\").\n", m.Name, m.ID)
	default:
		fmt.Fprintf(stdout, "%s (%s) updated. Approve the changes in the app (it shows as \"Changed\").\n", m.Name, m.ID)
	}

	for _, svc := range m.Services {
		if _, err := os.Stat(filepath.Join(p.SVDir, svc.Name, "run")); err != nil {
			fmt.Fprintf(stdout, "  note: service %s is not installed yet\n", svc.Name)
		}
	}

	return nil
}

func cmdApprove(args []string, stdout io.Writer, p Paths) error {
	if len(args) != 1 {
		return errors.New("usage: mcp-settings approve <id>")
	}

	cs, err := loadConnectors(p)
	if err != nil {
		return err
	}

	for _, c := range cs {
		if c.ID != args[0] {
			continue
		}

		if c.State == stateBroken {
			return fmt.Errorf("%s has a problem: %s", c.ID, c.Error)
		}

		if err := setApproval(p, c.ID, c.Hash); err != nil {
			return err
		}

		fmt.Fprintf(stdout, "%s approved.\n", c.name())

		return nil
	}

	return fmt.Errorf("no connector %q (see: mcp-settings check)", args[0])
}

func cmdCheck(stdout io.Writer, p Paths) error {
	cs, err := loadConnectors(p)
	if err != nil {
		return err
	}

	if _, _, err := loadAuth(p); err != nil {
		fmt.Fprintln(stdout, "Login: no password yet (run: mcp-settings set-password)")
	} else {
		fmt.Fprintln(stdout, "Login: password is set")
	}

	if len(cs) == 0 {
		fmt.Fprintln(stdout, "No connectors in", p.Connectors)

		return nil
	}

	for _, c := range cs {
		line := fmt.Sprintf("%-10s %-8s %s", c.ID, c.State, c.name())
		if c.Error != "" {
			line += "  -- " + c.Error
		}

		fmt.Fprintln(stdout, strings.TrimRight(line, " "))

		if c.Manifest == nil {
			continue
		}

		for _, svc := range c.Manifest.Services {
			if _, err := os.Stat(filepath.Join(p.SVDir, svc.Name, "run")); err != nil {
				fmt.Fprintf(stdout, "           service %s is not installed\n", svc.Name)
			}
		}

		for _, g := range c.Manifest.Settings {
			path, err := c.Manifest.settingsFile(p, g)
			if err != nil {
				continue
			}

			if _, err := os.Stat(path); err != nil {
				fmt.Fprintf(stdout, "           settings file %s is missing\n", g.File)
			}
		}

		for _, a := range c.Manifest.Actions {
			args, err := c.Manifest.command(p, a)
			if err != nil {
				continue
			}

			if _, err := os.Stat(args[0]); err != nil {
				fmt.Fprintf(stdout, "           button %q: %s is not installed\n", a.Label, args[0])
			}
		}
	}

	return nil
}
