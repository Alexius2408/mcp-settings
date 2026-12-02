package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// "mcp-settings demo" shows the app with made-up connectors, settings, logs
// and button output, in a temporary folder. Nothing real is read or changed,
// so it's safe for screenshots.

//go:embed all:demo
var demoFiles embed.FS

const demoPassword = "demo-password-123"

func cmdDemo(args []string, stdout io.Writer) error {
	port := 8799
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 1024 || n > 65535 {
			return errors.New("usage: mcp-settings demo [port 1024-65535]")
		}

		port = n
	}

	tmp, err := os.MkdirTemp("", "mcp-settings-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	p := newPaths(filepath.Join(tmp, "home"), filepath.Join(tmp, "usr"), filepath.Join(tmp, "usr", "var", "service"))
	p.Demo = true

	if err := writeDemo(p); err != nil {
		return err
	}

	listen := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	s, err := newServer(p, listen)
	if err != nil {
		return err
	}

	srv := &http.Server{Addr: listen, Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	go func() {
		<-ctx.Done()
		srv.Close()
	}()

	fmt.Fprintf(stdout, "Demo running on http://%s/\nLogin: user %s, password %s\nEverything is made up. Ctrl+C stops it and deletes the demo files.\n", listen, loginUser, demoPassword)

	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

// writeDemo copies demo/home into the fake home, demo/logs into the log
// folder and demo/out into a small program that buttons run.
func writeDemo(p Paths) error {
	err := fs.WalkDir(demoFiles, "demo", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		data, err := demoFiles.ReadFile(path)
		if err != nil {
			return err
		}

		rel := strings.TrimPrefix(path, "demo/")

		var dst string

		switch {
		case strings.HasPrefix(rel, "home/"):
			dst = filepath.Join(p.Home, strings.TrimPrefix(rel, "home/"))
		case strings.HasPrefix(rel, "logs/"):
			dst = filepath.Join(p.LogDir, strings.TrimPrefix(rel, "logs/"), "current")
		case strings.HasPrefix(rel, "out/"):
			dst = filepath.Join(p.Prefix, "share", "mcp-demo", strings.TrimPrefix(rel, "out/"))
		default:
			return nil
		}

		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}

		return os.WriteFile(dst, data, 0o600)
	})
	if err != nil {
		return err
	}

	// the program demo buttons run: prints a prepared answer
	bin := filepath.Join(p.Prefix, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		return err
	}

	script := "#!/system/bin/sh\nsleep 1\ncat \"$(dirname \"$0\")/../share/mcp-demo/$1.txt\" 2>/dev/null || echo done\n"
	if err := os.WriteFile(filepath.Join(bin, "demo-out"), []byte(script), 0o700); err != nil {
		return err
	}

	cs, err := loadConnectors(p)
	if err != nil {
		return err
	}

	for _, c := range cs {
		if c.Manifest == nil {
			return fmt.Errorf("demo connector %s: %s", c.ID, c.Error)
		}

		if err := setApproval(p, c.ID, c.Hash); err != nil {
			return err
		}

		for _, svc := range c.Manifest.Services {
			dir := filepath.Join(p.SVDir, svc.Name)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}

			if err := os.WriteFile(filepath.Join(dir, "run"), []byte("#!/system/bin/sh\n"), 0o700); err != nil {
				return err
			}
		}
	}

	return setPassword(p, demoPassword)
}
