package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const companyID = "c0ffee00-0000-0000-0000-000000000001"

// fakeBC is Entra + Business Central.
func fakeBC(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token"):
			r.ParseForm()
			if strings.HasPrefix(r.URL.Path, "/nosuch") {
				w.WriteHeader(400)
				w.Write([]byte(`{"error":"invalid_request","error_description":"AADSTS90002: Tenant 'nosuch' not found.\r\nTrace ID"}`))
				return
			}
			if r.Form.Get("client_secret") != "good" {
				w.WriteHeader(401)
				w.Write([]byte(`{"error":"invalid_client","error_description":"AADSTS7000215: Invalid client secret provided."}`))
				return
			}
			w.Write([]byte(`{"access_token":"tok"}`))
		case r.Header.Get("Authorization") != "Bearer tok":
			w.WriteHeader(401)
		case strings.HasSuffix(r.URL.Path, "/Production/api/v2.0/companies"):
			w.Write([]byte(`{"value":[{"id":"` + companyID + `","name":"MAFLAM","displayName":"Maflam Trading"}]}`))
		case strings.Contains(r.URL.Path, "/Production/api/totalretailzw/vantage/v1.0/companies("+companyID+")/retailStores"):
			w.Write([]byte(`{"value":[{"storeNo":"S01","name":"Main"}]}`))
		default:
			w.WriteHeader(404)
		}
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// fakeDocker answers the docker CLI calls the console makes.
type fakeDocker struct {
	mu      sync.Mutex
	calls   []string
	noImage bool
	taken   string // a VIRTUAL_HOST another project serves
}

func (f *fakeDocker) Run(_ context.Context, log func(string), args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cmd := strings.Join(args, " ")
	f.calls = append(f.calls, cmd)
	out := ""
	var err error
	switch {
	case args[0] == "image" && f.noImage:
		err = errors.New("no such image")
	case args[0] == "ps" && len(args) > 1 && args[1] == "-q":
		out = "id1 id2"
	case args[0] == "ps":
		out = "nginxproxy/nginx-proxy\nnginxproxy/acme-companion"
	case args[0] == "inspect" && strings.Contains(cmd, "com.docker.compose.project"):
		out = "/proxy|nginx|PATH=/bin;\n/sc-maflam-stocktake-proxy-1|sc-maflam|VIRTUAL_HOST=maflam.stockcount.totalretailzw.com;VIRTUAL_PORT=80;"
		if f.taken != "" {
			out += "\n/maflam-live-stocktake-proxy-1|maflam-live|VIRTUAL_HOST=" + f.taken + ";"
		}
	case args[0] == "inspect":
		out = "healthy"
	case strings.Contains(cmd, " ps -q stocktake-api"):
		out = "abc123"
	case strings.Contains(cmd, "system/info"):
		out = `{"erp_backend":"vantage","erp_label":"Vantage Retail","deployment_name":"Maflam","features":["label_worksheets","receipt_checks"]}`
	case strings.Contains(cmd, "psql"):
		out = "admin"
	case strings.Contains(cmd, " up -d"):
		out = "Container sc-maflam-stocktake-api-1  Started"
	}
	if log != nil && out != "" {
		for _, l := range strings.Split(out, "\n") {
			log(l)
		}
	}
	return out, err
}

func (f *fakeDocker) has(sub string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

func newTestApp(t *testing.T) (*App, *fakeDocker) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "releases"), 0o700)
	os.WriteFile(filepath.Join(home, "releases", "current"), []byte("2026.11.29-abc1234\n"), 0o600)
	bcs := fakeBC(t)
	hash, _ := bcrypt.GenerateFromPassword([]byte("secret-pw"), bcrypt.MinCost)
	cfg := Config{Home: home, BaseDomain: "stockcount.totalretailzw.com", ProxyNetwork: "nginx-proxy",
		LetsEncrypt: "auto", PublicIP: "72.60.20.70", AdminUser: "admin", AdminHash: string(hash),
		SessionKey: bytes.Repeat([]byte("k"), 32)}
	store, err := NewStore(home, cfg.BaseDomain)
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDocker{}
	a := NewApp(cfg, store, NewSettingsStore(home), &BC{LoginBase: bcs.URL, APIBase: bcs.URL + "/v2.0", HTTP: bcs.Client()}, d)
	a.Sleep = func(time.Duration) {}
	a.LookupHost = func(context.Context, string) ([]string, error) { return []string{"72.60.20.70"}, nil }
	a.HTTPSCheck = func(context.Context, string) error { return nil }
	return a, d
}

func validTenant() Tenant {
	return Tenant{Slug: "maflam", ClientName: "Maflam Trading", DeploymentName: "Maflam", Subdomain: "maflam", ERP: "vantage",
		BC: BCSettings{TenantID: "maflam.onmicrosoft.com", Environment: "Production", CompanyID: companyID, CompanyName: "Maflam Trading"}}
}

func TestValidation(t *testing.T) {
	a, _ := newTestApp(t)
	bad := validTenant()
	bad.Slug, bad.Subdomain, bad.DeploymentName = "Bad Slug", "console", ""
	_, err := a.Store.Create(bad)
	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Problems) != 3 {
		t.Fatalf("want 3 problems, got %v", err)
	}
	if _, err := a.Store.Create(validTenant()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.Create(validTenant()); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate code: %v", err)
	}
	other := validTenant()
	other.Slug = "maflam2"
	if _, err := a.Store.Create(other); !errors.As(err, &ve) || !strings.Contains(ve.Error(), "already used") {
		t.Fatalf("duplicate subdomain: %v", err)
	}
	q := validTenant()
	q.Slug, q.Subdomain, q.DeploymentName = "q", "q", "It's"
	if _, err := a.Store.Create(q); err == nil {
		t.Fatal("a quote in a value must be refused (the .env cannot hold it)")
	}
}

func TestRenderCompose(t *testing.T) {
	out, err := RenderCompose("maflam", StackParams{Release: "r1", Domain: "maflam.stockcount.totalretailzw.com", ProxyNetwork: "nginx-proxy", LetsEncrypt: true})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"name: sc-maflam", "image: stockcount-api:r1", "image: stockcount-proxy:r1",
		`VIRTUAL_HOST: "maflam.stockcount.totalretailzw.com"`, `LETSENCRYPT_HOST: "maflam.stockcount.totalretailzw.com"`,
		"OTP_EXPIRY_MINUTES: ${OTP_EXPIRY_MINUTES:-}", `name: "nginx-proxy"`} {
		if !strings.Contains(s, want) {
			t.Errorf("compose lacks %q", want)
		}
	}
	if strings.Contains(s, "container_name") || strings.Contains(s, "ports:") {
		t.Error("a tenant stack has no fixed names or published ports")
	}
	out, _ = RenderCompose("x", StackParams{Release: "r1", Domain: "x.stockcount.totalretailzw.com", ProxyNetwork: "nginx-proxy"})
	if !strings.Contains(string(out), `HTTPS_METHOD: "nohttps"`) || strings.Contains(string(out), "LETSENCRYPT_HOST") {
		t.Error("without acme-companion: nohttps and no LETSENCRYPT_HOST")
	}
	if _, err := RenderCompose("x", StackParams{Release: "r1; rm", Domain: "x.y.z", ProxyNetwork: "n"}); err == nil {
		t.Error("a bad release tag must be refused")
	}
}

func TestBCLookup(t *testing.T) {
	a, _ := newTestApp(t)
	ctx := context.Background()
	cs, err := a.BC.Companies(ctx, "maflam.onmicrosoft.com", "Production", "id", "good")
	if err != nil || len(cs) != 1 || cs[0].DisplayName != "Maflam Trading" {
		t.Fatalf("companies: %v %v", cs, err)
	}
	if _, err := a.BC.Companies(ctx, "maflam.onmicrosoft.com", "Sandbox", "id", "good"); err == nil || !strings.Contains(err.Error(), "no Business Central environment Sandbox") {
		t.Errorf("unknown environment: %v", err)
	}
	if _, err := a.BC.Companies(ctx, "maflam.onmicrosoft.com", "Production", "id", "bad"); err == nil || !strings.Contains(err.Error(), "secret is wrong") {
		t.Errorf("bad secret: %v", err)
	}
	if _, err := a.BC.Companies(ctx, "nosuch", "Production", "id", "good"); err == nil || !strings.Contains(err.Error(), "no Microsoft Entra tenant") {
		t.Errorf("bad tenant: %v", err)
	}
	st, err := a.BC.VantageCheck(ctx, "maflam.onmicrosoft.com", "Production", companyID, "id", "good")
	if err != nil || len(st) != 1 {
		t.Fatalf("vantage check: %v %v", st, err)
	}
	if _, err := a.BC.VantageCheck(ctx, "maflam.onmicrosoft.com", "Production", "11111111-0000-0000-0000-000000000001", "id", "good"); err == nil || !strings.Contains(err.Error(), "not in this company") {
		t.Errorf("no Vantage: %v", err)
	}
}

func TestPublish(t *testing.T) {
	a, d := newTestApp(t)
	a.Settings.Update(SettingsInput{DefaultClientID: strp("11111111-2222-3333-4444-555555555555"), DefaultClientSecret: strp("good"),
		SMSBaseURL: strp("https://sms.example"), SMSSender: strp("TOTALRTL")})
	tn := validTenant()
	tn.Tuning = map[string]string{"RECEIPT_MAX_AGE_MINUTES": "90"}
	if _, err := a.Store.Create(tn); err != nil {
		t.Fatal(err)
	}
	j := &Job{}
	if st := a.Publish(j, "maflam"); st != "ok" {
		t.Fatalf("publish: %s\n%s", st, strings.Join(j.Snapshot().Lines, "\n"))
	}
	res := j.Snapshot().Result
	if len(res["adminPassword"]) != 14 || res["url"] != "https://maflam.stockcount.totalretailzw.com" {
		t.Fatalf("result: %v", res)
	}
	got, _ := a.Store.Get("maflam")
	if got.Status != "published" || got.Release != "2026.11.29-abc1234" || got.AdminPwSetAt == nil {
		t.Fatalf("tenant after publish: %+v", got)
	}
	dir := a.Store.Dir("maflam")
	env, err := readEnvFile(filepath.Join(dir, "stack", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if env["VANTAGE_CLIENT_SECRET"] != "good" || env["SMS_SENDER"] != "TOTALRTL" || env["RECEIPT_MAX_AGE_MINUTES"] != "90" ||
		env["DEPLOYMENT_NAME"] != "Maflam" || len(env["DB_PASSWORD"]) < 40 {
		t.Fatalf("env: %v", env)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "stack", ".env")); fi.Mode().Perm() != 0o600 {
		t.Error(".env must be 0600")
	}
	if !d.has("compose -p sc-maflam") || !d.has("up -d --remove-orphans") || !d.has("UPDATE admin_users") {
		t.Fatalf("docker calls: %v", d.calls)
	}

	// Again: same database password, no new admin password.
	j2 := &Job{}
	if st := a.Publish(j2, "maflam"); st != "ok" {
		t.Fatalf("republish: %s", st)
	}
	env2, _ := readEnvFile(filepath.Join(dir, "stack", ".env"))
	if env2["DB_PASSWORD"] != env["DB_PASSWORD"] {
		t.Fatal("DB_PASSWORD changed on republish")
	}
	if j2.Snapshot().Result["adminPassword"] != "" {
		t.Error("the admin password is set only on the first publish")
	}

	// No certificate yet, DNS elsewhere: up, with a warning.
	a.LookupHost = func(context.Context, string) ([]string, error) { return []string{"1.2.3.4"}, nil }
	a.HTTPSCheck = func(context.Context, string) error { return errors.New("x509") }
	j3 := &Job{}
	if st := a.Publish(j3, "maflam"); st != "warning" {
		t.Fatalf("want warning, got %s", st)
	}

	// The old GitHub-deployed Maflam stack still serves the name: refused.
	d.taken = "maflam.stockcount.totalretailzw.com"
	j5 := &Job{}
	if st := a.Publish(j5, "maflam"); st != "failed" || !strings.Contains(strings.Join(j5.Snapshot().Lines, "\n"), "maflam-live") {
		t.Fatalf("domain taken: %s %v", st, j5.Snapshot().Lines)
	}
	d.taken = ""

	// No release images: refused before anything changes.
	d.noImage = true
	j4 := &Job{}
	if st := a.Publish(j4, "maflam"); st != "failed" || !strings.Contains(strings.Join(j4.Snapshot().Lines, "\n"), "release workflow") {
		t.Fatalf("missing images: %s %v", st, j4.Snapshot().Lines)
	}
}

func strp(s string) *string { return &s }

// A client on a name that already points at the box (no DNS change): the base domain itself.
func TestCustomDomain(t *testing.T) {
	a, d := newTestApp(t)
	a.Store.Reserve("console.72-60-20-70.sslip.io")
	a.Settings.Update(SettingsInput{DefaultClientID: strp("11111111-2222-3333-4444-555555555555"), DefaultClientSecret: strp("good")})
	tn := validTenant()
	tn.CustomDomain = "stockcount.totalretailzw.com"
	if _, err := a.Store.Create(tn); err != nil {
		t.Fatal(err)
	}
	other := validTenant()
	other.Slug, other.Subdomain, other.CustomDomain = "other", "other", "stockcount.totalretailzw.com"
	var ve *ValidationError
	if _, err := a.Store.Create(other); !errors.As(err, &ve) || !strings.Contains(err.Error(), "already used by Maflam") {
		t.Fatalf("same address twice: %v", err)
	}
	other.CustomDomain = "console.72-60-20-70.sslip.io"
	if _, err := a.Store.Create(other); err == nil || !strings.Contains(err.Error(), "console's own address") {
		t.Fatalf("the console's name: %v", err)
	}
	other.CustomDomain = "https://bad domain"
	if _, err := a.Store.Create(other); err == nil {
		t.Fatal("a bad domain must be refused")
	}
	other.CustomDomain = "other.72-60-20-70.sslip.io"
	if _, err := a.Store.Create(other); err != nil {
		t.Fatalf("sslip.io name: %v", err)
	}
	j := &Job{}
	if st := a.Publish(j, "maflam"); st != "ok" {
		t.Fatalf("publish: %s %v", st, j.Snapshot().Lines)
	}
	b, _ := os.ReadFile(filepath.Join(a.Store.Dir("maflam"), "stack", "docker-compose.yml"))
	if !strings.Contains(string(b), `VIRTUAL_HOST: "stockcount.totalretailzw.com"`) || !strings.Contains(string(b), `LETSENCRYPT_HOST: "stockcount.totalretailzw.com"`) {
		t.Fatalf("compose: %s", b)
	}
	if j.Snapshot().Result["url"] != "https://stockcount.totalretailzw.com" {
		t.Fatalf("url: %v", j.Snapshot().Result)
	}
	_ = d
}

func TestAPI(t *testing.T) {
	a, _ := newTestApp(t)
	a.Settings.Update(SettingsInput{DefaultClientID: strp("11111111-2222-3333-4444-555555555555"), DefaultClientSecret: strp("good")})
	srv := httptest.NewServer(Handler(a))
	defer srv.Close()
	var cookie *http.Cookie
	call := func(method, path string, body any, hdr bool) (int, map[string]any) {
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(b))
		if hdr {
			req.Header.Set("X-Console", "1")
		}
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
	if resp, err := http.Get(srv.URL + "/"); err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Security-Policy") == "" {
		t.Fatalf("page: %v %v", resp, err)
	}
	if code, _ := call("GET", "/api/me", nil, true); code != 401 {
		t.Fatalf("signed out: %d", code)
	}
	if code, _ := call("POST", "/api/login", map[string]string{"username": "admin", "password": "nope"}, true); code != 401 {
		t.Fatalf("wrong password: %d", code)
	}
	if code, _ := call("POST", "/api/login", map[string]string{"username": "admin", "password": "secret-pw"}, false); code != 403 {
		t.Fatalf("no X-Console header: %d", code)
	}
	if code, _ := call("POST", "/api/login", map[string]string{"username": "admin", "password": "secret-pw"}, true); code != 200 || cookie == nil {
		t.Fatalf("login: %d", code)
	}
	if code, _ := call("GET", "/api/me", nil, false); code != 403 {
		t.Fatalf("no header: %d", code)
	}
	if code, me := call("GET", "/api/me", nil, true); code != 200 || me["currentRelease"] != "2026.11.29-abc1234" {
		t.Fatalf("me: %d %v", code, me)
	}
	code, res := call("POST", "/api/bc/companies", map[string]string{"tenantId": "maflam.onmicrosoft.com", "environment": "Production"}, true)
	if code != 200 || len(res["companies"].([]any)) != 1 {
		t.Fatalf("companies: %d %v", code, res)
	}
	code, res = call("POST", "/api/tenants", map[string]string{"slug": "maflam", "clientName": "Maflam Trading", "deploymentName": "Maflam",
		"tenantId": "maflam.onmicrosoft.com", "environment": "Production", "companyId": companyID, "companyName": "Maflam Trading",
		"clientId": "22222222-2222-3333-4444-555555555555", "clientSecret": "own-secret"}, true)
	if code != 201 {
		t.Fatalf("create: %d %v", code, res)
	}
	tv := res["tenant"].(map[string]any)
	if tv["subdomain"] != "maflam" || tv["clientSecretSet"] != true || tv["bc"].(map[string]any)["clientSecret"] != nil {
		t.Fatalf("view must not carry the secret: %v", tv)
	}
	// Switching back to the default app drops the client's own secret.
	code, res = call("PUT", "/api/tenants/maflam", map[string]string{"clientId": ""}, true)
	if code != 200 || res["tenant"].(map[string]any)["clientSecretSet"] != false {
		t.Fatalf("back to default app: %d %v", code, res)
	}
	code, res = call("POST", "/api/tenants/maflam/publish", nil, true)
	if code != 202 {
		t.Fatalf("publish: %d %v", code, res)
	}
	id := res["jobId"].(string)
	var job map[string]any
	for i := 0; i < 200; i++ {
		_, job = call("GET", "/api/jobs/"+id, nil, true)
		if job["status"] != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job["status"] != "ok" {
		t.Fatalf("job: %v", job)
	}
	if code, _ := call("POST", "/api/tenants/maflam/remove", map[string]any{"confirm": "wrong"}, true); code != 400 {
		t.Fatalf("remove without confirm: %d", code)
	}
	code, res = call("POST", "/api/tenants/maflam/remove", map[string]any{"confirm": "maflam", "deleteData": true}, true)
	if code != 200 {
		t.Fatalf("delete: %d %v", code, res)
	}
	if _, err := a.Store.Get("maflam"); !errors.Is(err, ErrNotFound) {
		t.Fatal("the client's folder should be gone")
	}
}
