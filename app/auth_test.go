package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestPassword(t *testing.T) {
	p := testPaths(t)

	if _, _, err := loadAuth(p); err != errNoPassword {
		t.Fatalf("no password yet: %v", err)
	}

	pw, err := newPassword(p)
	if err != nil {
		t.Fatal(err)
	}

	if len(pw) != 24 {
		t.Errorf("password length %d", len(pw))
	}

	a, gen1, err := loadAuth(p)
	if err != nil {
		t.Fatal(err)
	}

	if !a.check(loginUser, pw) || a.check(loginUser, pw+"x") || a.check("admin", pw) || a.check(loginUser, "") {
		t.Error("check is wrong")
	}

	data, _ := os.ReadFile(authPath(p))
	if strings.Contains(string(data), pw) {
		t.Error("password stored in clear text")
	}

	info, _ := os.Stat(authPath(p))
	if info.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode %v", info.Mode().Perm())
	}

	pw2, _ := newPassword(p)

	_, gen2, _ := loadAuth(p)
	if gen1 == gen2 || pw == pw2 {
		t.Error("a new password must change the generation")
	}
}

func TestLockout(t *testing.T) {
	now := time.Unix(1000, 0)
	l := &lockout{now: func() time.Time { return now }}

	for range 4 {
		l.failed()
	}

	if l.wait() != 0 {
		t.Error("locked after 4 failures")
	}

	l.failed()

	if l.wait() != 30*time.Second {
		t.Errorf("after 5: %v", l.wait())
	}

	now = now.Add(31 * time.Second)
	l.failed()

	if l.wait() != 60*time.Second {
		t.Errorf("after 6: %v", l.wait())
	}

	for range 20 {
		l.failed()
	}

	if l.wait() != maxLock {
		t.Errorf("cap: %v", l.wait())
	}

	l.succeeded()

	if l.wait() != 0 {
		t.Error("success should unlock")
	}
}

func TestSessions(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &sessions{byID: map[string]*session{}, now: func() time.Time { return now }}

	ses := s.create("gen1")
	if s.get(ses.id, "gen1") == nil {
		t.Fatal("fresh session missing")
	}

	if s.get(ses.id, "gen2") != nil {
		t.Error("session survived a password change")
	}

	ses = s.create("gen1")
	now = now.Add(sessionIdle - time.Minute)

	if s.get(ses.id, "gen1") == nil {
		t.Error("expired too early")
	}

	now = now.Add(sessionIdle + time.Minute)

	if s.get(ses.id, "gen1") != nil {
		t.Error("idle session still valid")
	}

	ses = s.create("gen1")
	if s.recentlyConfirmed(ses) {
		t.Error("confirmed without password")
	}

	s.confirmed(ses)

	if !s.recentlyConfirmed(ses) {
		t.Error("not confirmed")
	}

	now = now.Add(reauthWindow + time.Second)

	if s.recentlyConfirmed(ses) {
		t.Error("confirmation lasted too long")
	}
}

func TestSetPasswordCommand(t *testing.T) {
	p := testPaths(t)
	good := "Kx7#mQ2v!Lp9_wZr4Tn8&yB3"

	set := func(input string) (string, int) {
		t.Helper()

		old := stdin
		stdin = strings.NewReader(input)

		defer func() { stdin = old }()

		var out strings.Builder
		code := run([]string{"set-password"}, &out, &out, p)

		return out.String(), code
	}

	for name, input := range map[string]string{
		"too short":    "short\nshort\n",
		"different":    good + "\n" + good + "x\n",
		"space at end": good + " \n" + good + " \n",
		"nothing":      "",
		"only once":    good + "\n",
		"control char": "Kx7#mQ2v!Lp9_wZr\t4Tn8\nKx7#mQ2v!Lp9_wZr\t4Tn8\n",
	} {
		if out, code := set(input); code == 0 {
			t.Errorf("%s: accepted: %s", name, out)
		}

		if _, _, err := loadAuth(p); err != errNoPassword {
			t.Errorf("%s: a password was stored", name)
		}
	}

	out, code := set(good + "\r\n" + good + "\r\n")
	if code != 0 || !strings.Contains(out, "Password saved") {
		t.Fatalf("good password refused: %s", out)
	}

	if strings.Contains(out, good) {
		t.Error("the password was printed")
	}

	a, gen1, err := loadAuth(p)
	if err != nil || !a.check(loginUser, good) || a.check(loginUser, good+"x") {
		t.Fatalf("stored password doesn't work: %v", err)
	}

	data, _ := os.ReadFile(authPath(p))
	if strings.Contains(string(data), good) {
		t.Error("password stored in clear text")
	}

	if _, code := set("Another-Long-Passphrase-42\nAnother-Long-Passphrase-42\n"); code != 0 {
		t.Fatal("second password refused")
	}

	if _, gen2, _ := loadAuth(p); gen1 == gen2 {
		t.Error("a new password must log everyone out")
	}
}
