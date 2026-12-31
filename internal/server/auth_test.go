package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
)

func TestAuthPathTraversalBlocked(t *testing.T) {
	orig := authPath
	authPath = t.TempDir()
	defer func() { authPath = orig }()

	badUsernames := []string{
		"../../etc/passwd",
		"../outside",
		"a/b",
		"a\\b",
		"",
		"bad user",
		strings.Repeat("a", 65),
	}
	for _, u := range badUsernames {
		if err := hashAndStore(Credentials{Username: u, Password: "secret"}); err == nil {
			t.Errorf("hashAndStore accepted unsafe username %q", u)
		}
		if err := auth(Credentials{Username: u, Password: "secret"}); err == nil {
			t.Errorf("auth accepted unsafe username %q", u)
		}
	}
}

func TestAuthSaltedAndLegacyCompat(t *testing.T) {
	orig := authPath
	authPath = t.TempDir()
	defer func() { authPath = orig }()

	creds := Credentials{Username: "alice_1", Password: "correct-horse-battery"}
	if err := hashAndStore(creds); err != nil {
		t.Fatalf("hashAndStore failed: %v", err)
	}
	// Duplicate registration must fail
	if err := hashAndStore(creds); err == nil {
		t.Fatalf("expected duplicate registration to fail")
	}

	raw, err := os.ReadFile(filepath.Join(authPath, creds.Username))
	if err != nil {
		t.Fatalf("read stored hash: %v", err)
	}
	if !strings.HasPrefix(string(raw), "v1$") {
		t.Fatalf("expected v1 salted format, got %q", string(raw))
	}

	if err := auth(creds); err != nil {
		t.Fatalf("auth with valid password failed: %v", err)
	}
	if err := auth(Credentials{Username: "alice_1", Password: "wrong"}); err == nil {
		t.Fatalf("auth with wrong password succeeded")
	}

	// Legacy raw 32-byte hash compatibility
	legacyCreds := Credentials{Username: "legacy_user", Password: "old-password"}
	legacyKey := argon2.IDKey([]byte(legacyCreds.Password), []byte(legacyCreds.Username), 1, 46*1024, 1, 32)
	if err := os.WriteFile(filepath.Join(authPath, legacyCreds.Username), legacyKey, 0600); err != nil {
		t.Fatalf("write legacy hash: %v", err)
	}
	if err := auth(legacyCreds); err != nil {
		t.Fatalf("legacy auth failed: %v", err)
	}
}

func TestTTLMapNoDeadlockOnError(t *testing.T) {
	m := NewTTLMap(10, 60, 60)
	u := &UserSession{Username: "alice"}
	if err := m.Put("k1", u); err != nil {
		t.Fatalf("Put k1 failed: %v", err)
	}
	// Duplicate Put previously leaked the mutex and deadlocked subsequent calls
	if err := m.Put("k1", u); err == nil {
		t.Fatalf("expected duplicate Put to error")
	}
	if err := m.Refresh("missing", "k2"); err == nil {
		t.Fatalf("expected Refresh missing key to error")
	}
	// Must not deadlock
	if got, err := m.Get("k1"); err != nil || got.Username != "alice" {
		t.Fatalf("Get after errors failed: got=%v err=%v", got, err)
	}
}

func TestRegisterAndSessionCookieHardening(t *testing.T) {
	orig := authPath
	authPath = t.TempDir()
	defer func() { authPath = orig }()

	req := httptest.NewRequest(http.MethodPost, "/fit/register", strings.NewReader(`{"username":"bob","password":"secret"}`))
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	Register(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	c := cookies[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie not hardened: HttpOnly=%v Secure=%v SameSite=%v", c.HttpOnly, c.Secure, c.SameSite)
	}
}
