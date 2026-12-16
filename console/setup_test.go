package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// With no password in console.env, the first visitor sets it; then it is an ordinary sign-in.
func TestFirstSignIn(t *testing.T) {
	a, _ := newTestApp(t)
	a.Cfg.AdminHash = ""
	srv := httptest.NewServer(Handler(a))
	defer srv.Close()
	var cookie *http.Cookie
	call := func(method, path string, body any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(b))
		req.Header.Set("X-Console", "1")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		for _, c := range resp.Cookies() {
			if c.Name == cookieName {
				cookie = c
			}
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	if code, s := call("GET", "/api/setup", nil); code != 200 || s["needed"] != true {
		t.Fatalf("setup state: %d %v", code, s)
	}
	if code, _ := call("POST", "/api/login", map[string]string{"username": "admin", "password": "anything-at-all"}); code != 409 {
		t.Fatalf("sign-in before the password is set: %d", code)
	}
	if code, _ := call("POST", "/api/setup", map[string]string{"password": "short"}); code != 400 {
		t.Fatalf("short password: %d", code)
	}
	if code, _ := call("POST", "/api/setup", map[string]string{"password": "a-long-first-password"}); code != 200 || cookie == nil {
		t.Fatalf("setup: %d", code)
	}
	if code, _ := call("GET", "/api/me", nil); code != 200 {
		t.Fatalf("signed in after setup: %d", code)
	}
	if code, _ := call("POST", "/api/setup", map[string]string{"password": "somebody-else-later"}); code != 409 {
		t.Fatalf("second setup must be refused: %d", code)
	}
	if code, s := call("GET", "/api/setup", nil); code != 200 || s["needed"] != false {
		t.Fatalf("setup state after: %d %v", code, s)
	}
	cookie = nil
	if code, _ := call("POST", "/api/login", map[string]string{"username": "admin", "password": "a-long-first-password"}); code != 200 {
		t.Fatalf("sign-in with the new password: %d", code)
	}
	if h := LoadAdminHash(a.Cfg.Home); h == "" || h != a.Cfg.AdminHash {
		t.Fatal("the hash must be kept in CONSOLE_HOME for the next start")
	}
	if fi, err := os.Stat(filepath.Join(a.Cfg.Home, AdminHashFile)); err != nil || (fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("hash file: %v %v", fi, err)
	}
}
