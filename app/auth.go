package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The login: one user and a long password, set only in Termux with
// "mcp-settings set-password" (your own, e.g. from a password manager) or
// "new-password" (random). Never through the web page, so no other app can
// claim it first. Only a salted hash is stored.

const loginUser = "settings"

const pbkdf2Iterations = 600_000 // OWASP's recommendation for PBKDF2-HMAC-SHA256

type authFile struct {
	User       string `json:"user"`
	Salt       string `json:"salt"`
	Iterations int    `json:"iterations"`
	Hash       string `json:"hash"`
}

func authPath(p Paths) string { return filepath.Join(p.Config, "auth.json") }

// newPassword makes a random password, stores its hash and returns it.
func newPassword(p Paths) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

	pw := make([]byte, 24)
	for i := range pw {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}

		pw[i] = alphabet[n.Int64()]
	}

	if err := storePassword(p, string(pw)); err != nil {
		return "", err
	}

	return string(pw), nil
}

const (
	minPasswordLen = 16
	maxPasswordLen = 256
)

// setPassword stores a password you chose, after checking it is long enough.
func setPassword(p Paths, pw string) error {
	if err := checkNewPassword(pw); err != nil {
		return err
	}

	return storePassword(p, pw)
}

func checkNewPassword(pw string) error {
	if n := len([]rune(pw)); n < minPasswordLen {
		return fmt.Errorf("too short (%d characters): use at least %d; a password manager can make a long one for you", n, minPasswordLen)
	}

	if len(pw) > maxPasswordLen {
		return fmt.Errorf("too long: at most %d characters", maxPasswordLen)
	}

	for _, r := range pw {
		if r < 0x20 || r == 0x7f {
			return errors.New("the password contains an invisible control character; copy it again")
		}
	}

	if strings.TrimSpace(pw) != pw {
		return errors.New("the password starts or ends with a space; copy it again without it")
	}

	return nil
}

// storePassword writes the salted hash. A new hash logs every session out.
func storePassword(p Paths, pw string) error {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}

	hash, err := pbkdf2.Key(sha256.New, pw, salt, pbkdf2Iterations, 32)
	if err != nil {
		return err
	}

	a := authFile{
		User:       loginUser,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Iterations: pbkdf2Iterations,
		Hash:       base64.StdEncoding.EncodeToString(hash),
	}

	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}

	if err := os.MkdirAll(p.Config, 0o700); err != nil {
		return err
	}

	return writeTemp(p.Config, authPath(p), append(data, '\n'))
}

var errNoPassword = errors.New("no password set yet: run mcp-settings set-password in Termux")

// loadAuth reads the stored hash. Its own hash serves as the "generation":
// a new password logs every session out.
func loadAuth(p Paths) (*authFile, string, error) {
	data, err := os.ReadFile(authPath(p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", errNoPassword
	}

	if err != nil {
		return nil, "", err
	}

	var a authFile
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, "", fmt.Errorf("auth.json: %w", err)
	}

	return &a, version(data), nil
}

func (a *authFile) check(user, password string) bool {
	salt, err1 := base64.StdEncoding.DecodeString(a.Salt)
	want, err2 := base64.StdEncoding.DecodeString(a.Hash)

	if err1 != nil || err2 != nil || a.Iterations < 1 {
		return false
	}

	got, err := pbkdf2.Key(sha256.New, password, salt, a.Iterations, len(want))
	if err != nil {
		return false
	}

	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(a.User)) == 1

	return subtle.ConstantTimeCompare(got, want) == 1 && userOK
}

// Lockout: every client is 127.0.0.1, so there is one counter for all.
// After 5 wrong passwords, logins stop for 30 s, then twice as long after
// each further wrong one, up to 15 minutes.

type lockout struct {
	mu       sync.Mutex
	failures int
	until    time.Time
	now      func() time.Time
}

const (
	freeAttempts = 5
	firstLock    = 30 * time.Second
	maxLock      = 15 * time.Minute
)

// wait returns how long logins are still blocked.
func (l *lockout) wait() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	if d := l.until.Sub(l.now()); d > 0 {
		return d
	}

	return 0
}

func (l *lockout) failed() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.failures++
	if l.failures < freeAttempts {
		return
	}

	d := firstLock << min(l.failures-freeAttempts, 10)
	l.until = l.now().Add(min(d, maxLock))
}

func (l *lockout) succeeded() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.failures = 0
	l.until = time.Time{}
}

// Sessions live in memory: restarting the app logs you out.

type session struct {
	id          string
	csrf        string
	generation  string
	created     time.Time
	lastSeen    time.Time
	reauthUntil time.Time
}

type sessions struct {
	mu   sync.Mutex
	byID map[string]*session
	now  func() time.Time
}

const (
	sessionIdle     = 12 * time.Hour
	sessionLifetime = 7 * 24 * time.Hour
	reauthWindow    = 5 * time.Minute
)

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}

	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *sessions) create(generation string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	ses := &session{id: randomToken(), csrf: randomToken(), generation: generation, created: now, lastSeen: now}
	s.byID[ses.id] = ses

	return ses
}

// get returns the live session for id, or nil.
func (s *sessions) get(id, generation string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()

	ses := s.byID[id]
	if ses == nil {
		return nil
	}

	now := s.now()
	if ses.generation != generation || now.Sub(ses.lastSeen) > sessionIdle || now.Sub(ses.created) > sessionLifetime {
		delete(s.byID, id)

		return nil
	}

	ses.lastSeen = now

	return ses
}

func (s *sessions) delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.byID, id)
}

func (s *sessions) confirmed(ses *session) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ses.reauthUntil = s.now().Add(reauthWindow)
}

func (s *sessions) recentlyConfirmed(ses *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.now().Before(ses.reauthUntil)
}
