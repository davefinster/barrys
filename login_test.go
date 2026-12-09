package main

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoginSource(t *testing.T) {
	var none *loginSource
	for name, s := range map[string]*loginSource{
		"nil":           none,
		"empty":         {},
		"email only":    {email: "half@example.com"},
		"password only": {password: "pw"},
	} {
		if s.configured() {
			t.Errorf("%s: configured", name)
		}
		if _, _, err := s.read(); !errors.Is(err, errNoLogin) {
			t.Errorf("%s: read error = %v, want errNoLogin", name, err)
		}
	}

	s := &loginSource{email: "env@example.com", password: "env-pass"}
	e, p, err := s.read()
	if !s.configured() || err != nil || e != "env@example.com" || p != "env-pass" {
		t.Errorf("a complete pair: configured=%v, read = %q, %q, %v", s.configured(), e, p, err)
	}
	if s.cacheEmail() != "env@example.com" || none.cacheEmail() != "" {
		t.Errorf("cacheEmail: %q and %q", s.cacheEmail(), none.cacheEmail())
	}
}

// EnsureAuth consults the token cache first, and logs in only when it has to.
func TestEnsureAuth(t *testing.T) {
	dir := t.TempDir() // keep the token cache away from ~/.config/barrys
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	cache := filepath.Join(dir, "barrys", "token.json")
	writeCache := func(email string) {
		t.Helper()
		b, _ := json.Marshal(cachedToken{Email: email, AccessToken: "cached-token", ExpiresAt: time.Now().Add(time.Hour)})
		if err := os.MkdirAll(filepath.Dir(cache), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cache, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	f := &probeFixture{now: time.Now()}
	tenant := httptest.NewServer(f.handler())
	defer tenant.Close()
	creds := &loginSource{email: "member@example.com", password: "pw"}

	t.Run("a cached token for this login needs no login", func(t *testing.T) {
		writeCache("member@example.com")
		c := NewClient(tenant.URL, "test-client")
		if err := c.EnsureAuth(creds); err != nil || c.Token != "cached-token" {
			t.Errorf("token %q, err %v; want the cached token", c.Token, err)
		}
	})

	t.Run("a cached token works with no login configured", func(t *testing.T) {
		c := NewClient(tenant.URL, "test-client")
		if err := c.EnsureAuth(&loginSource{}); err != nil || c.Token != "cached-token" {
			t.Errorf("token %q, err %v; want the cached token", c.Token, err)
		}
	})

	t.Run("another login's cached token is not used", func(t *testing.T) {
		writeCache("someone-else@example.com")
		c := NewClient(tenant.URL, "test-client")
		if err := c.EnsureAuth(creds); err != nil || c.Token != "fixture-token" {
			t.Fatalf("token %q, err %v; want a fresh login", c.Token, err)
		}
		b, err := os.ReadFile(cache)
		if err != nil {
			t.Fatal(err)
		}
		var ct cachedToken
		if json.Unmarshal(b, &ct) != nil || ct.Email != "member@example.com" || ct.AccessToken != "fixture-token" {
			t.Errorf("cache = %s; want this login's email and the new token", b)
		}
		if st, err := os.Stat(cache); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("cache mode %v, err %v; want 0600", st.Mode().Perm(), err)
		}
	})

	t.Run("no login and no cache is an error", func(t *testing.T) {
		if err := os.Remove(cache); err != nil {
			t.Fatal(err)
		}
		c := NewClient(tenant.URL, "test-client")
		if err := c.EnsureAuth(&loginSource{}); !errors.Is(err, errNoLogin) {
			t.Errorf("err = %v, want errNoLogin", err)
		}
	})
}
