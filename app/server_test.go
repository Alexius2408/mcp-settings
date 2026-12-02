package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testApp struct {
	t    *testing.T
	p    Paths
	srv  *server
	ts   *httptest.Server
	c    *http.Client
	pw   string
	csrf string
	base string
}

const demoManifest = `{
  "id": "demo", "name": "Demo", "description": "Test connector",
  "services": [{"name": "demo-svc", "label": "Demo service"}, {"name": "demo-self", "self": true}],
  "settings": [
    {"title": "Main", "file": "~/.config/demo/env", "restart": ["demo-svc"], "fields": [
      {"key": "DEMO_PROMPT", "label": "Prompt", "type": "text"},
      {"key": "DEMO_THREADS", "label": "Threads", "type": "int", "min": 1, "max": 8},
      {"key": "DEMO_ON", "label": "On", "type": "bool"},
      {"key": "DEMO_LANG", "label": "Lang", "type": "enum", "options": ["de", "en"]},
      {"key": "DEMO_ALLOW", "label": "Allowed", "type": "string", "security": true},
      {"key": "DEMO_URL", "label": "URL", "type": "string", "readonly": true},
      {"key": "DEMO_SECRET", "label": "Secret", "type": "secret"}
    ]}
  ],
  "actions": [
    {"id": "hello", "label": "Say hello", "category": "status", "command": ["~/bin/hello", "world"]},
    {"id": "danger", "label": "Danger", "category": "security", "command": ["~/bin/hello", "danger"], "confirm": true}
  ]
}`

func newTestApp(t *testing.T) *testApp {
	t.Helper()

	p := testPaths(t)
	a := &testApp{t: t, p: p}

	pw, err := newPassword(p)
	if err != nil {
		t.Fatal(err)
	}

	a.pw = pw

	os.MkdirAll(filepath.Join(p.Home, ".config", "demo"), 0o700)
	os.WriteFile(filepath.Join(p.Home, ".config", "demo", "env"), []byte(
		"DEMO_PROMPT=\"Servus\"\nDEMO_THREADS=4\nDEMO_ON=true\nDEMO_LANG=de\nDEMO_ALLOW=one@g.us\nDEMO_URL=https://x.ts.net\nDEMO_SECRET=supersecretvalue123\nOTHER=keep me\n"), 0o600)
	addService(t, p, "demo-svc", true)
	addService(t, p, "demo-self", true)
	writeExec(t, filepath.Join(p.Home, "bin", "hello"), "#!/bin/sh\necho \"hello $1 from $HOME\"\necho \"secret is supersecretvalue123\"\n")
	installConnector(t, p, "demo", demoManifest)

	srv, err := newServer(p, "127.0.0.1:8765")
	if err != nil {
		t.Fatal(err)
	}

	srv.restart = func(f func()) { f() }
	a.srv = srv
	a.ts = httptest.NewServer(srv.handler())
	t.Cleanup(a.ts.Close)
	a.base = a.ts.URL

	jar, _ := cookiejar.New(nil)
	a.c = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	return a
}

// do sends a request as Firefox would: Host 127.0.0.1:8765, same-origin.
func (a *testApp) do(method, path string, body io.Reader, hdr map[string]string) *http.Response {
	a.t.Helper()

	req, err := http.NewRequest(method, a.base+path, body)
	if err != nil {
		a.t.Fatal(err)
	}

	req.Host = "127.0.0.1:8765"
	req.Header.Set("Sec-Fetch-Site", "same-origin")

	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}

	res, err := a.c.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}

	return res
}

func (a *testApp) login(user, pw string) *http.Response {
	form := url.Values{"username": {user}, "password": {pw}}

	return a.do("POST", "/login", strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

func (a *testApp) signIn() {
	a.t.Helper()

	res := a.login(loginUser, a.pw)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" {
		a.t.Fatalf("login: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	var s map[string]any
	a.json("GET", "/api/session", nil, &s, 200)
	a.csrf = s["csrf"].(string)
}

func (a *testApp) json(method, path string, body any, out any, wantStatus int) map[string]any {
	a.t.Helper()

	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}

	res := a.do(method, path, r, map[string]string{"X-CSRF-Token": a.csrf, "Content-Type": "application/json"})
	defer res.Body.Close()

	data, _ := io.ReadAll(res.Body)
	if res.StatusCode != wantStatus {
		a.t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.StatusCode, wantStatus, data)
	}

	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			a.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}

	m := map[string]any{}
	json.Unmarshal(data, &m)

	return m
}

func TestHostAndOriginChecks(t *testing.T) {
	a := newTestApp(t)
	a.signIn()

	// DNS rebinding: any other host name gets nothing
	req, _ := http.NewRequest("GET", a.base+"/api/connectors", nil)
	req.Host = "evil.example:8765"
	res, _ := a.c.Do(req)

	if res.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("evil host: %d", res.StatusCode)
	}

	req, _ = http.NewRequest("GET", a.base+"/", nil)
	req.Host = "localhost:8765"
	res, _ = a.c.Do(req)

	if res.StatusCode != http.StatusTemporaryRedirect || res.Header.Get("Location") != "http://127.0.0.1:8765/" {
		t.Errorf("localhost: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// a website open in Firefox can't post here
	res = a.do("POST", "/api/connectors/demo/services/demo-svc/stop", strings.NewReader("{}"),
		map[string]string{"X-CSRF-Token": a.csrf, "Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"})
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site post: %d", res.StatusCode)
	}

	// another app without the CSRF token
	res = a.do("POST", "/api/connectors/demo/services/demo-svc/stop", strings.NewReader("{}"), map[string]string{"Sec-Fetch-Site": ""})
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("post without token: %d", res.StatusCode)
	}

	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options"} {
		if res.Header.Get(h) == "" {
			t.Errorf("missing header %s", h)
		}
	}
}

func TestLoginFlow(t *testing.T) {
	a := newTestApp(t)

	res := a.do("GET", "/", nil, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/login" {
		t.Errorf("signed out /: %d", res.StatusCode)
	}

	res = a.do("GET", "/api/connectors", nil, nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("signed out api: %d", res.StatusCode)
	}

	res = a.login(loginUser, "wrong")
	if res.Header.Get("Location") != "/login?e=wrong" {
		t.Errorf("wrong password: %s", res.Header.Get("Location"))
	}

	for range 4 {
		a.login(loginUser, "wrong")
	}

	// locked: even the right password is refused for now
	res = a.login(loginUser, a.pw)
	if !strings.HasPrefix(res.Header.Get("Location"), "/login?e=locked") {
		t.Errorf("not locked: %s", res.Header.Get("Location"))
	}

	a.srv.lock.succeeded() // as if the wait had passed
	a.signIn()

	var cookie *http.Cookie

	for _, c := range a.login(loginUser, a.pw).Cookies() {
		if c.Name == cookieName {
			cookie = c
		}
	}

	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie: %+v", cookie)
	}

	a.signIn()
	a.json("GET", "/api/connectors", nil, nil, 200)

	// a new password logs everyone out
	newPassword(a.p)
	a.json("GET", "/api/connectors", nil, nil, 401)

	data, _ := os.ReadFile(filepath.Join(a.p.State, "audit.log"))
	if !strings.Contains(string(data), `"event":"login-failed"`) || !strings.Contains(string(data), `"event":"login"`) {
		t.Errorf("audit log: %s", data)
	}
}

func TestReviewAndApprove(t *testing.T) {
	a := newTestApp(t)
	a.signIn()

	var list []connectorSummary
	a.json("GET", "/api/connectors", nil, &list, 200)

	if len(list) != 1 || list[0].State != stateNew {
		t.Fatalf("list: %+v", list)
	}

	var v connectorView
	a.json("GET", "/api/connectors/demo", nil, &v, 200)

	for _, g := range v.Settings {
		for _, f := range g.Fields {
			if f.Value != "" || f.Set {
				t.Errorf("value shown before approval: %+v", f)
			}
		}
	}

	if v.Actions[0].Command != "~/bin/hello world" {
		t.Errorf("command shown: %q", v.Actions[0].Command)
	}

	a.json("GET", "/api/connectors/demo/status", nil, nil, 409)
	a.json("POST", "/api/connectors/demo/actions/hello", nil, nil, 409)

	// approval needs the password again
	res := a.json("POST", "/api/connectors/demo/approve", map[string]string{"hash": v.Hash}, nil, 401)
	if res["reauth"] != true {
		t.Errorf("approve without password: %v", res)
	}

	a.json("POST", "/api/reauth", map[string]string{"password": "nope"}, nil, 403)
	a.json("POST", "/api/reauth", map[string]string{"password": a.pw}, nil, 200)
	a.json("POST", "/api/connectors/demo/approve", map[string]string{"hash": "stale"}, nil, 409)
	a.json("POST", "/api/connectors/demo/approve", map[string]string{"hash": v.Hash}, nil, 200)
	a.json("GET", "/api/connectors/demo", nil, &v, 200)

	if v.State != stateReady {
		t.Errorf("state after approval: %s", v.State)
	}
}

func approved(t *testing.T) *testApp {
	a := newTestApp(t)
	a.signIn()

	cs, _ := loadConnectors(a.p)
	setApproval(a.p, "demo", cs[0].Hash)

	return a
}

func TestSettings(t *testing.T) {
	a := approved(t)

	var v connectorView
	a.json("GET", "/api/connectors/demo", nil, &v, 200)

	fields := map[string]fieldView{}
	for _, f := range v.Settings[0].Fields {
		fields[f.Key] = f
	}

	if fields["DEMO_PROMPT"].Value != "Servus" || fields["DEMO_THREADS"].Value != "4" || fields["DEMO_URL"].Value != "https://x.ts.net" {
		t.Errorf("values: %+v", fields)
	}

	if fields["DEMO_SECRET"].Value != "" || !fields["DEMO_SECRET"].Set {
		t.Errorf("secret leaked or not marked set: %+v", fields["DEMO_SECRET"])
	}

	version := v.Settings[0].Version
	save := func(values map[string]string, want int) map[string]any {
		return a.json("POST", "/api/connectors/demo/settings", saveRequest{Group: 0, Version: version, Values: values, Restart: true}, nil, want)
	}

	// validation errors per field
	res := save(map[string]string{"DEMO_THREADS": "99", "DEMO_LANG": "fr", "DEMO_PROMPT": "a\"b", "DEMO_ON": "yes"}, 200)
	errs, _ := res["errors"].(map[string]any)

	for _, k := range []string{"DEMO_THREADS", "DEMO_LANG", "DEMO_PROMPT", "DEMO_ON"} {
		if errs[k] == nil {
			t.Errorf("no error for %s: %v", k, res)
		}
	}

	save(map[string]string{"NOT_DECLARED": "x"}, 400)

	// a normal change: written, service restarted, other lines kept
	os.Remove(filepath.Join(a.p.SVDir, "sv-calls"))

	res = save(map[string]string{"DEMO_PROMPT": "Servus Leute, gibt's was?", "DEMO_THREADS": "6", "DEMO_URL": "https://evil", "DEMO_SECRET": ""}, 200)
	if res["ok"] != true {
		t.Fatalf("save: %v", res)
	}

	data, _ := os.ReadFile(filepath.Join(a.p.Home, ".config", "demo", "env"))
	for _, want := range []string{`DEMO_PROMPT="Servus Leute, gibt's was?"`, `DEMO_THREADS="6"`, "DEMO_URL=https://x.ts.net", "DEMO_SECRET=supersecretvalue123", "OTHER=keep me"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("file lacks %q:\n%s", want, data)
		}
	}

	calls, _ := os.ReadFile(filepath.Join(a.p.SVDir, "sv-calls"))
	if !strings.Contains(string(calls), "restart demo-svc") {
		t.Errorf("not restarted: %s", calls)
	}

	// the old version is now stale
	save(map[string]string{"DEMO_PROMPT": "x"}, 409)

	a.json("GET", "/api/connectors/demo", nil, &v, 200)
	version = v.Settings[0].Version

	// secret and security settings need the password again
	res = save(map[string]string{"DEMO_SECRET": "newsecret456"}, 401)
	if res["reauth"] != true {
		t.Errorf("secret without password: %v", res)
	}

	save(map[string]string{"DEMO_ALLOW": "two@g.us"}, 401)
	a.json("POST", "/api/reauth", map[string]string{"password": a.pw}, nil, 200)
	save(map[string]string{"DEMO_SECRET": "newsecret456", "DEMO_ALLOW": "two@g.us"}, 200)

	data, _ = os.ReadFile(filepath.Join(a.p.Home, ".config", "demo", "env"))
	if !strings.Contains(string(data), `DEMO_SECRET="newsecret456"`) || !strings.Contains(string(data), `DEMO_ALLOW="two@g.us"`) {
		t.Errorf("secret not saved:\n%s", data)
	}

	audit, _ := os.ReadFile(filepath.Join(a.p.State, "audit.log"))
	if strings.Contains(string(audit), "newsecret456") || strings.Contains(string(audit), "Servus") || !strings.Contains(string(audit), "DEMO_SECRET") {
		t.Errorf("audit log must list keys, never values:\n%s", audit)
	}
}

func TestServicesLogsActions(t *testing.T) {
	a := approved(t)

	var st []ServiceStatus
	a.json("GET", "/api/connectors/demo/status", nil, &st, 200)

	if len(st) != 2 || st[0].State != "run" || st[0].PID != 4242 || st[0].Seconds != 3725 {
		t.Errorf("status: %+v", st)
	}

	a.json("POST", "/api/connectors/demo/services/demo-svc/stop", nil, nil, 200)
	a.json("GET", "/api/connectors/demo/status", nil, &st, 200)

	if st[0].State != "down" {
		t.Errorf("after stop: %+v", st[0])
	}

	a.json("POST", "/api/connectors/demo/services/demo-self/stop", nil, nil, 502)
	a.json("POST", "/api/connectors/demo/services/demo-self/restart", nil, nil, 200)
	a.json("POST", "/api/connectors/demo/services/other/stop", nil, nil, 404)
	a.json("POST", "/api/connectors/demo/services/demo-svc/kill", nil, nil, 400)

	// logs, with secrets hidden
	os.MkdirAll(filepath.Join(a.p.LogDir, "demo-svc"), 0o700)
	var log strings.Builder
	for i := range 40 {
		fmt.Fprintf(&log, "line %d\n", i)
	}

	log.WriteString("token supersecretvalue123 used\nlast line\n")
	os.WriteFile(filepath.Join(a.p.LogDir, "demo-svc", "current"), []byte(log.String()), 0o600)

	var logs struct {
		Lines []string `json:"lines"`
	}
	a.json("GET", "/api/connectors/demo/logs?service=demo-svc&lines=20", nil, &logs, 200)

	if n := len(logs.Lines); n != 20 || logs.Lines[0] != "line 22" || logs.Lines[n-2] != "token ••• used" || logs.Lines[n-1] != "last line" {
		t.Errorf("logs: %q", logs.Lines)
	}

	a.json("GET", "/api/connectors/demo/logs?service=../../etc", nil, nil, 404)

	// a button runs its fixed command
	var job JobView
	a.json("POST", "/api/connectors/demo/actions/hello", nil, &job, 200)

	for i := 0; job.Running && i < 50; i++ {
		time.Sleep(50 * time.Millisecond)
		a.json("GET", "/api/jobs/"+job.ID, nil, &job, 200)
	}

	if job.ExitCode != 0 || !strings.Contains(job.Output, "hello world from "+a.p.Home) || strings.Contains(job.Output, "supersecretvalue123") {
		t.Errorf("job: %+v", job)
	}

	res := a.json("POST", "/api/connectors/demo/actions/danger", nil, nil, 401)
	if res["reauth"] != true {
		t.Errorf("confirm button ran without password: %v", res)
	}

	a.json("POST", "/api/connectors/demo/actions/nope", nil, nil, 404)
}

const listManifest = `{
  "id": "chats", "name": "Chats",
  "services": [{"name": "chat-svc"}],
  "settings": [{"title": "Chats", "file": "~/.config/chats/env", "restart": ["chat-svc"], "fields": [
    {"key": "ALLOW", "label": "Chats", "type": "list", "security": true, "required": true,
     "pattern": "[0-9]{6,20}|[0-9]+@chat\\.example|[0-9]+@lid|[0-9]+(-[0-9]+)?@g\\.us",
     "choices": "~/.local/state/chats/chat-list.json"}
  ]}]
}`

func TestListField(t *testing.T) {
	a := newTestApp(t)
	a.signIn()

	os.MkdirAll(filepath.Join(a.p.Home, ".config", "chats"), 0o700)
	os.WriteFile(filepath.Join(a.p.Home, ".config", "chats", "env"), []byte("ALLOW=120363412220169356@g.us\n"), 0o600)
	addService(t, a.p, "chat-svc", true)
	installConnector(t, a.p, "chats", listManifest)

	cs, _ := loadConnectors(a.p)
	for _, c := range cs {
		setApproval(a.p, c.ID, c.Hash)
	}

	view := func() fieldView {
		var v connectorView
		a.json("GET", "/api/connectors/chats", nil, &v, 200)

		return v.Settings[0].Fields[0]
	}

	// Before the bridge wrote its list: the IDs, and a note why there are no names.
	f := view()
	if len(f.Items) != 1 || f.Items[0].Label != "120363412220169356@g.us" || f.ChoicesStatus != "missing" {
		t.Errorf("without list: %+v", f)
	}

	var res struct {
		Results []choice `json:"results"`
		Total   int      `json:"total"`
		Status  string   `json:"status"`
	}

	a.json("GET", "/api/connectors/chats/choices?group=0&key=ALLOW&q=mike", nil, &res, 200)
	if res.Status != "missing" {
		t.Errorf("search without list: %+v", res)
	}

	writeChoices(t, filepath.Join(a.p.Home, ".local", "state", "chats", "chat-list.json"), sampleChoices)

	f = view()
	if f.Items[0].Label != "MotoOne" || f.ChoicesStatus != "" {
		t.Errorf("with list: %+v", f)
	}

	a.json("GET", "/api/connectors/chats/choices?group=0&key=ALLOW&q=mike", nil, &res, 200)
	if len(res.Results) != 3 || res.Results[0].Label != "Mike Tyler" || res.Total != 3 {
		t.Errorf("search: %+v", res)
	}

	a.json("GET", "/api/connectors/chats/choices?group=0&key=NOPE&q=x", nil, nil, 404)
	a.json("GET", "/api/connectors/chats/choices?group=7&key=ALLOW&q=x", nil, nil, 400)

	var cv connectorView
	a.json("GET", "/api/connectors/chats", nil, &cv, 200)

	save := func(v string, want int) map[string]any {
		return a.json("POST", "/api/connectors/chats/settings", saveRequest{Group: 0, Version: cv.Settings[0].Version, Values: map[string]string{"ALLOW": v}, Restart: true}, nil, want)
	}

	// The chat list asks for the password again.
	if r := save("120363412220169356@g.us,436641111111@chat.example", 401); r["reauth"] != true {
		t.Errorf("no password asked: %v", r)
	}

	a.json("POST", "/api/reauth", map[string]string{"password": a.pw}, nil, 200)

	if r := save("120363412220169356@g.us, evil;rm,", 200); r["errors"] == nil {
		t.Errorf("bad item accepted: %v", r)
	}

	if r := save(" , ", 200); r["errors"] == nil {
		t.Errorf("empty list accepted: %v", r)
	}

	if r := save(" 120363412220169356@g.us , 436641111111@chat.example,99@lid,436641111111@chat.example, 436649999999 ", 200); r["ok"] != true {
		t.Fatalf("save: %v", r)
	}

	data, _ := os.ReadFile(filepath.Join(a.p.Home, ".config", "chats", "env"))
	if !strings.Contains(string(data), `ALLOW="120363412220169356@g.us,436641111111@chat.example,99@lid,436649999999"`) {
		t.Errorf("file: %s", data)
	}

	f = view()
	if len(f.Items) != 4 || f.Items[2].Label != "Lena" || f.Items[3].Label != "+436649999999" {
		t.Errorf("items after save: %+v", f.Items)
	}
}
