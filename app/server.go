package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFiles embed.FS

const cookieName = "settings_manager_session"

type server struct {
	p        Paths
	host     string // the one Host header accepted, e.g. 127.0.0.1:8765
	alias    string // localhost:8765, redirected to host
	sessions *sessions
	lock     *lockout
	jobs     *jobs
	audit    *auditLog
	web      fs.FS
	now      func() time.Time
	restart  func(func()) // runs the app's own restart after the reply
}

func newServer(p Paths, listen string) (*server, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, err
	}

	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("listen address %s must be a loopback address like 127.0.0.1", listen)
	}

	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		return nil, err
	}

	return &server{
		p:        p,
		host:     listen,
		alias:    net.JoinHostPort("localhost", port),
		sessions: &sessions{byID: map[string]*session{}, now: time.Now},
		lock:     &lockout{now: time.Now},
		jobs:     &jobs{byID: map[string]*Job{}, running: map[string]*Job{}},
		audit:    &auditLog{path: filepath.Join(p.State, "audit.log")},
		web:      sub,
		now:      time.Now,
		restart: func(f func()) {
			go func() { time.Sleep(500 * time.Millisecond); f() }()
		},
	}, nil
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", s.page("index.html", true))
	mux.HandleFunc("GET /login", s.page("login.html", false))
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("GET /app.js", s.static("app.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /login.js", s.static("login.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /app.css", s.static("app.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /favicon.svg", s.static("favicon.svg", "image/svg+xml"))

	mux.HandleFunc("GET /api/session", s.api(s.getSession))
	mux.HandleFunc("POST /api/logout", s.api(s.logout))
	mux.HandleFunc("POST /api/reauth", s.api(s.reauth))
	mux.HandleFunc("GET /api/connectors", s.api(s.listConnectors))
	mux.HandleFunc("GET /api/connectors/{id}", s.api(s.getConnector))
	mux.HandleFunc("GET /api/connectors/{id}/status", s.api(s.getStatus))
	mux.HandleFunc("POST /api/connectors/{id}/services/{name}/{op}", s.api(s.controlService))
	mux.HandleFunc("GET /api/connectors/{id}/logs", s.api(s.getLogs))
	mux.HandleFunc("GET /api/connectors/{id}/choices", s.api(s.searchChoices))
	mux.HandleFunc("POST /api/connectors/{id}/settings", s.api(s.saveSettings))
	mux.HandleFunc("POST /api/connectors/{id}/actions/{action}", s.api(s.runAction))
	mux.HandleFunc("POST /api/connectors/{id}/approve", s.api(s.approve))
	mux.HandleFunc("GET /api/jobs/{job}", s.api(s.getJob))

	cop := http.NewCrossOriginProtection()

	return s.checkHost(securityHeaders(cop.Handler(mux)))
}

// checkHost only answers requests addressed to 127.0.0.1:<port>. Pages
// under any other name (DNS rebinding) get nothing.
func (s *server) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == s.host {
			next.ServeHTTP(w, r)

			return
		}

		if r.Host == s.alias && r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/") {
			http.Redirect(w, r, "http://"+s.host+r.URL.RequestURI(), http.StatusTemporaryRedirect)

			return
		}

		http.Error(w, "wrong address: open http://"+s.host+"/", http.StatusMisdirectedRequest)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; "+
			"connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		next.ServeHTTP(w, r)
	})
}

func (s *server) static(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(s.web, name)
		if err != nil {
			http.NotFound(w, r)

			return
		}

		w.Header().Set("Content-Type", contentType)
		w.Write(data)
	}
}

// page serves an HTML page; the app page needs a login, the login page
// sends you on when you're already logged in.
func (s *server) page(name string, needLogin bool) http.HandlerFunc {
	serve := s.static(name, "text/html; charset=utf-8")

	return func(w http.ResponseWriter, r *http.Request) {
		ses := s.current(r)
		if needLogin && ses == nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)

			return
		}

		if !needLogin && ses != nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)

			return
		}

		serve(w, r)
	}
}

// current returns the request's live session, or nil.
func (s *server) current(r *http.Request) *session {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return nil
	}

	_, generation, err := loadAuth(s.p)
	if err != nil {
		return nil
	}

	return s.sessions.get(c.Value, generation)
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	if wait := s.lock.wait(); wait > 0 {
		http.Redirect(w, r, "/login?e=locked&wait="+strconv.Itoa(int(wait.Seconds())+1), http.StatusSeeOther)

		return
	}

	auth, generation, err := loadAuth(s.p)
	if err != nil {
		slog.Error("login", "err", err)
		http.Redirect(w, r, "/login?e=nopassword", http.StatusSeeOther)

		return
	}

	if !auth.check(r.PostFormValue("username"), r.PostFormValue("password")) {
		s.lock.failed()
		s.audit.write("login-failed", "", nil)
		http.Redirect(w, r, "/login?e=wrong", http.StatusSeeOther)

		return
	}

	s.lock.succeeded()

	if old, err := r.Cookie(cookieName); err == nil {
		s.sessions.delete(old.Value)
	}

	ses := s.sessions.create(generation)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: ses.id, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionLifetime.Seconds()),
	})
	s.audit.write("login", "", nil)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// API plumbing.

type apiError struct {
	status int
	msg    string
	reauth bool
}

func (e *apiError) Error() string { return e.msg }

func fail(status int, format string, args ...any) error {
	return &apiError{status: status, msg: fmt.Sprintf(format, args...)}
}

var errReauth = &apiError{status: http.StatusUnauthorized, msg: "Enter your password to confirm.", reauth: true}

type apiHandler func(w http.ResponseWriter, r *http.Request, ses *session) (any, error)

func (s *server) api(h apiHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ses := s.current(r)
		if ses == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "You are signed out.", "login": true})

			return
		}

		if r.Method != http.MethodGet {
			got := r.Header.Get("X-CSRF-Token")
			if subtle.ConstantTimeCompare([]byte(got), []byte(ses.csrf)) != 1 {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "Security check failed; reload the page."})

				return
			}
		}

		out, err := h(w, r, ses)

		var ae *apiError

		switch {
		case errors.As(err, &ae):
			body := map[string]any{"error": ae.msg}
			if ae.reauth {
				body["reauth"] = true
			}

			writeJSON(w, ae.status, body)
		case err != nil:
			slog.Error("api", "path", r.URL.Path, "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		default:
			writeJSON(w, http.StatusOK, out)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(v); err != nil {
		return fail(http.StatusBadRequest, "bad request: %v", err)
	}

	return nil
}

func (s *server) getSession(_ http.ResponseWriter, _ *http.Request, ses *session) (any, error) {
	return map[string]any{"csrf": ses.csrf, "user": loginUser, "version": appVersion}, nil
}

func (s *server) logout(w http.ResponseWriter, _ *http.Request, ses *session) (any, error) {
	s.sessions.delete(ses.id)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	s.audit.write("logout", "", nil)

	return map[string]any{"ok": true}, nil
}

func (s *server) reauth(_ http.ResponseWriter, r *http.Request, ses *session) (any, error) {
	var body struct {
		Password string `json:"password"`
	}

	if err := decode(r, &body); err != nil {
		return nil, err
	}

	if wait := s.lock.wait(); wait > 0 {
		return nil, fail(http.StatusTooManyRequests, "Too many wrong passwords. Try again in %d seconds.", int(wait.Seconds())+1)
	}

	auth, _, err := loadAuth(s.p)
	if err != nil {
		return nil, err
	}

	if !auth.check(loginUser, body.Password) {
		s.lock.failed()
		s.audit.write("confirm-failed", "", nil)

		return nil, fail(http.StatusForbidden, "Wrong password.")
	}

	s.lock.succeeded()
	s.sessions.confirmed(ses)

	return map[string]any{"ok": true}, nil
}

// Connectors.

type connectorSummary struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Short string `json:"short"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

func shortName(c *Connector) string {
	if c.Manifest != nil && c.Manifest.Short != "" {
		return c.Manifest.Short
	}

	r := []rune(strings.ToUpper(c.name()))
	if len(r) > 2 {
		r = r[:2]
	}

	return string(r)
}

func (s *server) listConnectors(_ http.ResponseWriter, _ *http.Request, _ *session) (any, error) {
	cs, err := loadConnectors(s.p)
	if err != nil {
		return nil, err
	}

	out := []connectorSummary{}
	for _, c := range cs {
		out = append(out, connectorSummary{ID: c.ID, Name: c.name(), Short: shortName(c), State: c.State, Error: c.Error})
	}

	return out, nil
}

// connector finds a connector; with ready set it must also be approved.
func (s *server) connector(id string, ready bool) (*Connector, error) {
	cs, err := loadConnectors(s.p)
	if err != nil {
		return nil, err
	}

	for _, c := range cs {
		if c.ID != id {
			continue
		}

		if ready && c.State != stateReady {
			return nil, fail(http.StatusConflict, "This connector needs your approval first.")
		}

		return c, nil
	}

	return nil, fail(http.StatusNotFound, "No connector %q.", id)
}

type fieldView struct {
	Field
	Value   string `json:"value"`
	Set     bool   `json:"set,omitempty"`     // secrets: whether a value exists
	Complex bool   `json:"complex,omitempty"` // value can only be edited in Termux
	// Lists: the items with their names, and why there is nothing to search.
	Items         []choice `json:"items,omitempty"`
	ChoicesStatus string   `json:"choices_status,omitempty"`
}

type groupView struct {
	Index   int         `json:"index"`
	Title   string      `json:"title"`
	File    string      `json:"file"`
	Restart []string    `json:"restart"`
	Missing bool        `json:"missing,omitempty"`
	Version string      `json:"version"`
	Fields  []fieldView `json:"fields"`
	Error   string      `json:"error,omitempty"`
}

type actionView struct {
	ID       string      `json:"id"`
	Label    string      `json:"label"`
	Help     string      `json:"help,omitempty"`
	Category string      `json:"category"`
	Confirm  bool        `json:"confirm"`
	Command  string      `json:"command"`
	Inputs   []inputView `json:"inputs,omitempty"`
	Hidden   bool        `json:"hidden,omitempty"` // show_if says no: not on the page, still in the review
}

type connectorView struct {
	connectorSummary
	Description string       `json:"description,omitempty"`
	Hash        string       `json:"hash"`
	Services    []Service    `json:"services"`
	Settings    []groupView  `json:"settings"`
	Actions     []actionView `json:"actions"`
}

func (s *server) getConnector(_ http.ResponseWriter, r *http.Request, _ *session) (any, error) {
	c, err := s.connector(r.PathValue("id"), false)
	if err != nil {
		return nil, err
	}

	v := connectorView{
		connectorSummary: connectorSummary{ID: c.ID, Name: c.name(), Short: shortName(c), State: c.State, Error: c.Error},
		Hash:             c.Hash,
		Services:         []Service{},
		Settings:         []groupView{},
		Actions:          []actionView{},
	}

	m := c.Manifest
	if m == nil {
		return v, nil
	}

	v.Description = m.Description
	v.Services = append(v.Services, m.Services...)

	for _, a := range m.Actions {
		args, _ := m.command(s.p, a)
		v.Actions = append(v.Actions, actionView{ID: a.ID, Label: a.Label, Help: a.Help, Category: a.Category, Confirm: a.Confirm, Command: s.p.displayCommand(args), Inputs: inputViews(s.p, c.ID, a), Hidden: !s.p.visible(a)})
	}

	for i, g := range m.Settings {
		gv := groupView{Index: i, Title: g.Title, File: g.File, Restart: append([]string{}, g.Restart...), Fields: []fieldView{}}

		var f *envFile
		// Values are only read once the connector is approved.
		if c.State == stateReady {
			path, err := m.settingsFile(s.p, g)
			if err == nil {
				f, err = readEnvFile(path)
			}

			if err != nil {
				gv.Error = err.Error()
			} else {
				gv.Missing = !f.Exists
				gv.Version = f.Version
			}
		}

		for _, fl := range g.Fields {
			fv := fieldView{Field: fl}

			if f != nil {
				cur, ok := f.Values[fl.Key]
				fv.Complex = cur.Complex

				switch {
				case fl.Type == "secret":
					fv.Set = ok && cur.Value != ""
				case ok && !cur.Complex:
					fv.Value = cur.Value
				}

				if fl.Type == "list" && !cur.Complex {
					fv.Items, fv.ChoicesStatus = s.listItems(m, fl, fv.Value)
				}
			}

			gv.Fields = append(gv.Fields, fv)
		}

		v.Settings = append(v.Settings, gv)
	}

	return v, nil
}

func (s *server) getStatus(_ http.ResponseWriter, r *http.Request, _ *session) (any, error) {
	c, err := s.connector(r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}

	out := make([]ServiceStatus, len(c.Manifest.Services))

	var wg sync.WaitGroup
	for i, svc := range c.Manifest.Services {
		wg.Add(1)

		go func() {
			defer wg.Done()

			out[i] = s.p.status(r.Context(), svc)
		}()
	}

	wg.Wait()

	return out, nil
}

func (s *server) controlService(_ http.ResponseWriter, r *http.Request, _ *session) (any, error) {
	c, err := s.connector(r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}

	svc, ok := c.Manifest.service(r.PathValue("name"))
	if !ok {
		return nil, fail(http.StatusNotFound, "This connector has no service %q.", r.PathValue("name"))
	}

	op := r.PathValue("op")
	if !slices.Contains([]string{"start", "stop", "restart"}, op) {
		return nil, fail(http.StatusBadRequest, "Unknown operation %q.", op)
	}

	s.audit.write("service", c.ID, map[string]any{"service": svc.Name, "op": op})

	if svc.Self && op == "restart" {
		s.restart(func() {
			if err := s.p.control(context.Background(), svc, op); err != nil {
				slog.Error("restart self", "err", err)
			}
		})

		return map[string]any{"ok": true, "self": true}, nil
	}

	if err := s.p.control(r.Context(), svc, op); err != nil {
		return nil, fail(http.StatusBadGateway, "%v", err)
	}

	return map[string]any{"ok": true}, nil
}

// listItems names a list field's items and says why searching may not work.
func (s *server) listItems(m *Manifest, f Field, value string) ([]choice, string) {
	items := splitList(value)
	if f.Choices == "" {
		return describe(items, nil), ""
	}

	list, err := s.choices(m, f)

	return describe(items, list), choicesStatus(err)
}

func (s *server) choices(m *Manifest, f Field) (*choiceList, error) {
	path, err := m.choicesFile(s.p, f)
	if err != nil {
		return nil, err
	}

	return loadChoices(path)
}

func choicesStatus(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errNoChoices):
		return "missing"
	default:
		return err.Error()
	}
}

// searchChoices searches a list field's choices: ?group=0&key=KEY&q=mike.
func (s *server) searchChoices(_ http.ResponseWriter, r *http.Request, _ *session) (any, error) {
	c, err := s.connector(r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}

	q := r.URL.Query()

	g, err := strconv.Atoi(q.Get("group"))
	if err != nil || g < 0 || g >= len(c.Manifest.Settings) {
		return nil, fail(http.StatusBadRequest, "Unknown settings group.")
	}

	idx := slices.IndexFunc(c.Manifest.Settings[g].Fields, func(f Field) bool { return f.Key == q.Get("key") })
	if idx < 0 || c.Manifest.Settings[g].Fields[idx].Choices == "" {
		return nil, fail(http.StatusNotFound, "This setting has nothing to search.")
	}

	text := q.Get("q")
	if len(text) > 200 {
		text = text[:200]
	}

	list, err := s.choices(c.Manifest, c.Manifest.Settings[g].Fields[idx])
	if err != nil {
		return map[string]any{"results": []choice{}, "total": 0, "status": choicesStatus(err)}, nil
	}

	results, total := list.search(text)

	return map[string]any{"results": results, "total": total, "updated": list.Updated}, nil
}

func (s *server) getLogs(_ http.ResponseWriter, r *http.Request, _ *session) (any, error) {
	c, err := s.connector(r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}

	name := r.URL.Query().Get("service")
	if _, ok := c.Manifest.service(name); !ok {
		return nil, fail(http.StatusNotFound, "This connector has no service %q.", name)
	}

	lines := 200
	if n, err := strconv.Atoi(r.URL.Query().Get("lines")); err == nil {
		lines = min(max(n, 20), 1000)
	}

	out, err := s.p.tailLog(name, lines)
	if err != nil {
		return nil, err
	}

	red := s.p.secretsOf(c.Manifest)
	for i := range out {
		out[i] = red.apply(out[i])
	}

	return map[string]any{"service": name, "lines": out}, nil
}

type saveRequest struct {
	Group   int               `json:"group"`
	Version string            `json:"version"`
	Values  map[string]string `json:"values"`
	Restart bool              `json:"restart"`
}

var fieldErrorRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (s *server) saveSettings(_ http.ResponseWriter, r *http.Request, ses *session) (any, error) {
	c, err := s.connector(r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}

	var req saveRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}

	m := c.Manifest
	if req.Group < 0 || req.Group >= len(m.Settings) {
		return nil, fail(http.StatusBadRequest, "Unknown settings group.")
	}

	g := m.Settings[req.Group]

	path, err := m.settingsFile(s.p, g)
	if err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}

	f, err := readEnvFile(path)
	if err != nil {
		return nil, err
	}

	if req.Version != f.Version {
		return nil, fail(http.StatusConflict, "%s was changed outside the app. Reload the page and try again.", g.File)
	}

	changes := map[string]string{}
	errs := map[string]string{}
	security := false

	for key := range req.Values {
		if !fieldErrorRe.MatchString(key) || !slices.ContainsFunc(g.Fields, func(f Field) bool { return f.Key == key }) {
			return nil, fail(http.StatusBadRequest, "Unknown setting %q.", key)
		}
	}

	for _, fl := range g.Fields {
		v, given := req.Values[fl.Key]
		if !given || fl.ReadOnly {
			continue
		}

		cur := f.Values[fl.Key]

		if fl.Type == "secret" && v == "" {
			continue // empty secret field: keep the stored value
		}

		if fl.Type == "list" {
			v = strings.Join(splitList(v), ",")
		}

		if fl.Type != "secret" && !cur.Complex && v == cur.Value {
			continue
		}

		if cur.Complex {
			errs[fl.Key] = "This value uses shell features; edit it in Termux."

			continue
		}

		if err := checkField(fl, v); err != nil {
			errs[fl.Key] = err.Error()

			continue
		}

		changes[fl.Key] = v

		if fl.Security || fl.Type == "secret" {
			security = true
		}
	}

	if len(errs) > 0 {
		return map[string]any{"ok": false, "errors": errs}, nil
	}

	if len(changes) == 0 {
		return map[string]any{"ok": true, "changed": []string{}, "restarted": []string{}}, nil
	}

	if security && !s.sessions.recentlyConfirmed(ses) {
		return nil, errReauth
	}

	if !f.Exists {
		if _, err := os.Stat(filepath.Dir(path)); err != nil {
			return nil, fail(http.StatusBadRequest, "The folder of %s doesn't exist.", g.File)
		}
	}

	data, err := f.updated(changes)
	if err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}

	if err := writeFileAtomic(path, data, f.Data, f.Exists); err != nil {
		return nil, err
	}

	keys := sortedKeys(changes)
	s.audit.write("settings", c.ID, map[string]any{"file": g.File, "keys": keys})

	restarted := []string{}
	failed := map[string]string{}

	if req.Restart {
		for _, name := range g.Restart {
			svc, _ := m.service(name)

			st := s.p.status(r.Context(), svc)
			if st.State != "run" {
				continue
			}

			if err := s.p.control(r.Context(), svc, "restart"); err != nil {
				failed[name] = err.Error()
			} else {
				restarted = append(restarted, name)
			}
		}
	}

	return map[string]any{"ok": true, "changed": keys, "restarted": restarted, "restart_failed": failed}, nil
}

func checkField(f Field, v string) error {
	if err := checkWritable(v); err != nil {
		return err
	}

	if f.Required && strings.TrimSpace(v) == "" {
		return errors.New("This setting can't be empty.")
	}

	switch f.Type {
	case "int":
		if v == "" && !f.Required {
			return nil
		}

		n, err := strconv.Atoi(v)
		if err != nil {
			return errors.New("Enter a whole number.")
		}

		if f.Min != nil && n < *f.Min {
			return fmt.Errorf("The smallest allowed value is %d.", *f.Min)
		}

		if f.Max != nil && n > *f.Max {
			return fmt.Errorf("The largest allowed value is %d.", *f.Max)
		}
	case "bool":
		if v != "true" && v != "false" {
			return errors.New("Must be true or false.")
		}
	case "enum":
		if !slices.Contains(f.Options, v) {
			return errors.New("Choose one of the listed values.")
		}
	case "string":
		if f.Pattern != "" && v != "" && !regexp.MustCompile("^(?:"+f.Pattern+")$").MatchString(v) {
			return errors.New("This value doesn't have the expected format.")
		}
	case "list":
		items := splitList(v)
		if f.Required && len(items) == 0 {
			return errors.New("Add at least one.")
		}

		if f.Pattern != "" {
			re := regexp.MustCompile("^(?:" + f.Pattern + ")$")
			for _, item := range items {
				if !re.MatchString(item) {
					return fmt.Errorf("%q doesn't have the expected format.", item)
				}
			}
		}
	}

	if len(v) > 4000 {
		return errors.New("Too long (at most 4000 characters).")
	}

	return nil
}

func (s *server) runAction(_ http.ResponseWriter, r *http.Request, ses *session) (any, error) {
	c, err := s.connector(r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}

	a, ok := c.Manifest.action(r.PathValue("action"))
	if !ok || !s.p.visible(a) {
		return nil, fail(http.StatusNotFound, "This connector has no button %q.", r.PathValue("action"))
	}

	var body struct {
		Inputs map[string]int `json:"inputs"`
	}

	if r.ContentLength != 0 {
		if err := decode(r, &body); err != nil {
			return nil, err
		}
	}

	extra, err := inputArgs(a, body.Inputs)
	if err != nil {
		return nil, err
	}

	if a.Confirm && !s.sessions.recentlyConfirmed(ses) {
		return nil, errReauth
	}

	args, err := c.Manifest.command(s.p, a)
	if err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}

	args = append(args, extra...)

	if err := saveLastInputs(s.p, c.ID, a, body.Inputs); err != nil {
		s.audit.write("error", c.ID, map[string]any{"action": a.ID, "error": "could not remember inputs: " + err.Error()})
	}

	if info, err := os.Stat(args[0]); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return nil, fail(http.StatusBadGateway, "%s is not installed.", s.p.displayCommand(args[:1]))
	}

	j, started := s.jobs.start(s.p, c.ID, a, args, s.p.secretsOf(c.Manifest), func(j *Job) {
		v := j.view()
		entry := map[string]any{"action": a.ID, "exit_code": v.ExitCode}
		if v.Error != "" {
			entry["error"] = v.Error
		}
		s.audit.write("action-done", c.ID, entry)
	})

	if !started {
		return nil, fail(http.StatusConflict, "%q is still running for this connector.", j.view().Label)
	}

	s.audit.write("action", c.ID, map[string]any{"action": a.ID})

	return j.view(), nil
}

func (s *server) getJob(_ http.ResponseWriter, r *http.Request, _ *session) (any, error) {
	j := s.jobs.get(r.PathValue("job"))
	if j == nil {
		return nil, fail(http.StatusNotFound, "Unknown job.")
	}

	return j.view(), nil
}

func (s *server) approve(_ http.ResponseWriter, r *http.Request, ses *session) (any, error) {
	var body struct {
		Hash string `json:"hash"`
	}

	if err := decode(r, &body); err != nil {
		return nil, err
	}

	c, err := s.connector(r.PathValue("id"), false)
	if err != nil {
		return nil, err
	}

	if c.State == stateBroken {
		return nil, fail(http.StatusConflict, "This connector file has a problem: %s", c.Error)
	}

	if c.Hash != body.Hash {
		return nil, fail(http.StatusConflict, "The connector file changed while you were looking at it. Review it again.")
	}

	if !s.sessions.recentlyConfirmed(ses) {
		return nil, errReauth
	}

	if err := setApproval(s.p, c.ID, c.Hash); err != nil {
		return nil, err
	}

	s.audit.write("approve", c.ID, map[string]any{"hash": c.Hash[:12]})

	return map[string]any{"ok": true}, nil
}

// auditLog records what was done, never values.
type auditLog struct {
	mu   sync.Mutex
	path string
}

func (a *auditLog) write(event, connector string, details map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()

	entry := map[string]any{"time": time.Now().Format(time.RFC3339), "event": event}
	if connector != "" {
		entry["connector"] = connector
	}

	for k, v := range details {
		entry[k] = v
	}

	line, err := json.Marshal(entry)
	if err != nil {
		return
	}

	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		return
	}

	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()

	f.Write(append(line, '\n'))
}
