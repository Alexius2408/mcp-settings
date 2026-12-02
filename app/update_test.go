package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"1.0.1", "1.0.0", true}, {"1.10.0", "1.9.9", true}, {"2.0.0", "1.99.99", true},
		{"1.0.0", "1.0.0", false}, {"1.0.0", "1.0.1", false}, {"x", "1.0.0", false},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

func TestShowIf(t *testing.T) {
	p := testPaths(t)
	os.MkdirAll(filepath.Join(p.Home, "bin"), 0o700)

	missing := Action{ShowIfMissing: "~/bin/rish"}
	exists := Action{ShowIfExists: "~/bin/rish"}

	if !p.visible(missing) || p.visible(exists) || !p.visible(Action{}) {
		t.Fatal("before: wrong")
	}

	os.WriteFile(filepath.Join(p.Home, "bin", "rish"), []byte("x"), 0o700)

	if p.visible(missing) || !p.visible(exists) {
		t.Fatal("after: wrong")
	}

	for _, bad := range []Action{{ShowIfExists: "/etc/x"}, {ShowIfMissing: "~/../x"}, {ShowIfExists: "~/a", ShowIfMissing: "~/b"}} {
		if checkShowIf(bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestRegisterAndCheck(t *testing.T) {
	p := testPaths(t)

	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/someone/phone-mcp/releases/latest":
			w.Write([]byte(`{"tag_name":"v1.2.0"}`))
		case "/repos/someone/untis-mcp/releases/latest":
			w.Write([]byte(`{"tag_name":"v1.0.0"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	t.Setenv("MCP_SETTINGS_GITHUB_API", gh.URL)

	reg := func(body string) (int, string) {
		f := filepath.Join(t.TempDir(), "x.json")
		os.WriteFile(f, []byte(body), 0o600)

		var out strings.Builder
		code := run([]string{"register", f}, &out, &out, p)

		return code, out.String()
	}

	if code, out := reg(`{"name":"phone-mcp","title":"Phone MCP","repo":"someone/phone-mcp","version":"v1.0.0"}`); code != 0 {
		t.Fatal(out)
	}

	if code, out := reg(`{"name":"untis-mcp","title":"Untis MCP","repo":"someone/untis-mcp","version":"1.0.0"}`); code != 0 {
		t.Fatal(out)
	}

	for _, bad := range []string{
		`{"name":"../x","title":"X","repo":"a/b","version":"1.0.0"}`,
		`{"name":"x","title":"X","repo":"a/b/c","version":"1.0.0"}`,
		`{"name":"x","title":"X","repo":"a/b","version":"one"}`,
		`{"name":"x","title":"X","repo":"a/b","version":"1.0.0","extra":1}`,
	} {
		if code, _ := reg(bad); code == 0 {
			t.Errorf("accepted %s", bad)
		}
	}

	var out strings.Builder
	if code := run([]string{"update", "check"}, &out, &out, p); code != 0 {
		t.Fatal(out.String())
	}

	if !strings.Contains(out.String(), "Phone MCP          1.0.0 → 1.2.0 is out") || !strings.Contains(out.String(), "Untis MCP          1.0.0 – up to date") {
		t.Errorf("check output:\n%s", out.String())
	}

	out.Reset()
	if code := run([]string{"update", "install", "nothing-here"}, &out, &out, p); code == 0 {
		t.Error("install of unknown name worked")
	}
}

func TestListenOf(t *testing.T) {
	p := testPaths(t)

	if listenOf(p) != fallbackListen {
		t.Fatal("no file: want fallback")
	}

	os.MkdirAll(p.Config, 0o700)
	os.WriteFile(filepath.Join(p.Config, "listen"), []byte("127.0.0.1:8899\n"), 0o600)

	if got := listenOf(p); got != "127.0.0.1:8899" {
		t.Fatalf("got %s", got)
	}

	os.WriteFile(filepath.Join(p.Config, "listen"), []byte("0.0.0.0:80\n"), 0o600)

	if listenOf(p) != fallbackListen {
		t.Fatal("public address accepted")
	}
}
