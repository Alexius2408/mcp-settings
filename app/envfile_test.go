package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseShellWord(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{`plain`, "plain", true},
		{`"Servus Leute, fürs Motorrad."`, "Servus Leute, fürs Motorrad.", true},
		{`'single $NOT expanded'`, "single $NOT expanded", true},
		{`'it'\''s'`, "it's", true},
		{`"a \"quoted\" word"`, `a "quoted" word`, true},
		{`sqlite:///data/x.db`, "sqlite:///data/x.db", true},
		{`120363412220169356@g.us`, "120363412220169356@g.us", true},
		{`"-mc 0"  # comment`, "-mc 0", true},
		{`value # comment`, "value", true},
		{``, "", true},
		{`""`, "", true},
		{`$HOME/x`, "", false},
		{`"$HOME/x"`, "", false},
		{"`date`", "", false},
		{`two words`, "", false},
		{`"unclosed`, "", false},
		{`a;b`, "", false},
	}
	for _, c := range cases {
		got, ok := parseShellWord(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("parseShellWord(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

const sampleEnv = `# example settings
EXAMPLE_MCP_TOKEN=abcdef0123456789
EXAMPLE_MCP_ADDR=127.0.0.1:8080
DATABASE_URL=sqlite:///home/u/.local/state/example-mcp/example.db
EXAMPLE_MCP_WHISPER_PROMPT="Some example text."
EXAMPLE_MCP_WHISPER_THREADS=4
EXAMPLE_MCP_WHISPER_PROMPT="Hello, this is just an example sentence."
EXAMPLE_MCP_WHISPER_ARGS="-mc 0"
WEIRD=$HOME/x
`

func TestEnvFileReadAndUpdate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "env")

	if err := os.WriteFile(path, []byte(sampleEnv), 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := readEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := f.Values["EXAMPLE_MCP_WHISPER_PROMPT"].Value; got != "Hello, this is just an example sentence." {
		t.Errorf("last definition should win, got %q", got)
	}

	if !f.Values["WEIRD"].Complex {
		t.Error("$HOME value should be complex")
	}

	if f.Values["EXAMPLE_MCP_WHISPER_ARGS"].Value != "-mc 0" {
		t.Errorf("args = %q", f.Values["EXAMPLE_MCP_WHISPER_ARGS"].Value)
	}

	data, err := f.updated(map[string]string{
		"EXAMPLE_MCP_WHISPER_PROMPT":  "Servus, gibt's was Neues? Patrick, Hugo.",
		"EXAMPLE_MCP_WHISPER_THREADS": "6",
		"EXAMPLE_MCP_AUTO_TRANSCRIBE": "true",
	})
	if err != nil {
		t.Fatal(err)
	}

	out := string(data)
	for _, want := range []string{
		"# example settings\n",
		"EXAMPLE_MCP_TOKEN=abcdef0123456789\n",
		"EXAMPLE_MCP_WHISPER_PROMPT=\"Some example text.\"\n", // earlier duplicate untouched
		"EXAMPLE_MCP_WHISPER_THREADS=\"6\"\n",
		"EXAMPLE_MCP_WHISPER_PROMPT=\"Servus, gibt's was Neues? Patrick, Hugo.\"\n",
		"WEIRD=$HOME/x\n",
		"EXAMPLE_MCP_AUTO_TRANSCRIBE=\"true\"\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("updated file lacks %q:\n%s", want, out)
		}
	}

	if strings.Count(out, "\n") != strings.Count(sampleEnv, "\n")+1 {
		t.Errorf("line count changed unexpectedly:\n%s", out)
	}

	// Reading it back gives the new values.
	if err := writeFileAtomic(path, data, f.Data, true); err != nil {
		t.Fatal(err)
	}

	g, err := readEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if g.Values["EXAMPLE_MCP_WHISPER_PROMPT"].Value != "Servus, gibt's was Neues? Patrick, Hugo." || g.Values["EXAMPLE_MCP_WHISPER_THREADS"].Value != "6" {
		t.Errorf("read back: %+v", g.Values)
	}

	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}

	bak, err := os.ReadFile(path + ".bak")
	if err != nil || string(bak) != sampleEnv {
		t.Errorf("backup = %q, %v", bak, err)
	}

	if f.Version == g.Version {
		t.Error("version should change with the content")
	}
}

func TestEnvFileWriteIsShellSafe(t *testing.T) {
	for _, bad := range []string{"a\"b", "a$b", "a`b", `a\b`, "a\nb", "a\x00b", "a\rb"} {
		if err := checkWritable(bad); err == nil {
			t.Errorf("checkWritable(%q) should fail", bad)
		}
	}

	if err := checkWritable("Servus, gibt's #1 – Grüß euch! (ok) & mehr"); err != nil {
		t.Errorf("normal text refused: %v", err)
	}

	f := &envFile{}
	if _, err := f.updated(map[string]string{"bad key": "x"}); err == nil {
		t.Error("invalid key accepted")
	}

	data, err := f.updated(map[string]string{"NEW": "a b"})
	if err != nil || string(data) != "NEW=\"a b\"\n" {
		t.Errorf("new file: %q, %v", data, err)
	}
}

func TestEnvFileMissing(t *testing.T) {
	f, err := readEnvFile(filepath.Join(t.TempDir(), "nope"))
	if err != nil || f.Exists || len(f.Values) != 0 {
		t.Errorf("missing file: %+v, %v", f, err)
	}
}
