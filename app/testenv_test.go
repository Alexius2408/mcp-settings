package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// testPaths builds a small Termux-like folder tree with a stand-in for sv.
func testPaths(t *testing.T) Paths {
	t.Helper()

	root := t.TempDir()
	home := filepath.Join(root, "home")
	prefix := filepath.Join(root, "usr")
	p := newPaths(home, prefix, filepath.Join(prefix, "var", "service"))

	for _, d := range []string{
		filepath.Join(home, ".config"), filepath.Join(home, "bin"), filepath.Join(prefix, "bin"), p.SVDir, p.LogDir,
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Termux has the usual tools in $PREFIX/bin; the scripts here need a few.
	for _, tool := range []string{"touch", "rm", "sleep", "cat"} {
		if real, err := exec.LookPath(tool); err == nil {
			os.Symlink(real, filepath.Join(prefix, "bin", tool))
		}
	}

	// sv stand-in: "up" marks a service running, "down" stopped; every call is logged.
	writeExec(t, filepath.Join(prefix, "bin", "sv"), `#!/bin/sh
op=$1; dir=$2; name=${dir##*/}
echo "$op $name" >> "$dir/../sv-calls"
[ -f "$dir/run" ] || { echo "fail: $name: unable to change to service directory: file does not exist"; exit 1; }
case $op in
up|restart) touch "$dir/fake-up"; echo "ok: run: $name: (pid 4242) 0s" ;;
down) rm -f "$dir/fake-up"; echo "ok: down: $name: 0s" ;;
status) if [ -f "$dir/fake-up" ]; then echo "run: $name: (pid 4242) 3725s; run: log: (pid 1) 9999s"; else echo "down: $name: 12s, normally up; run: log: (pid 1) 9999s"; fi ;;
esac
`)

	return p
}

// writeExec writes a small script. Termux has no /bin/sh, so "#!/bin/sh"
// is pointed at the sh that is really there.
func writeExec(t *testing.T, path, content string) {
	t.Helper()

	if rest, ok := strings.CutPrefix(content, "#!/bin/sh\n"); ok {
		sh, err := exec.LookPath("sh")
		if err != nil {
			sh = "/bin/sh"
		}

		content = "#!" + sh + "\n" + rest
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
}

func addService(t *testing.T, p Paths, name string, running bool) {
	t.Helper()

	writeExec(t, filepath.Join(p.SVDir, name, "run"), "#!/bin/sh\nexec sleep 1000\n")

	if running {
		if err := os.WriteFile(filepath.Join(p.SVDir, name, "fake-up"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// installConnector puts a connector file in place like "mcp-settings add".
func installConnector(t *testing.T, p Paths, id, json string) {
	t.Helper()

	dir := filepath.Join(p.Connectors, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(p.Connectors, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(json), 0o600); err != nil {
		t.Fatal(err)
	}
}
