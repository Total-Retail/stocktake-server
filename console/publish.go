package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Config is how the console is set up on the box (environment variables, see main.go).
type Config struct {
	Home          string // where tenants, settings and releases live
	BaseDomain    string // stockcount.totalretailzw.com
	ProxyNetwork  string // nginx-proxy's docker network
	LetsEncrypt   string // auto | yes | no
	PublicIP      string // the box's public address, for the DNS check ("" = no check)
	ConsoleDomain string // the console's own address (no client may take it)
	AdminUser     string
	AdminHash     string // bcrypt
	SessionKey    []byte
	Addr          string
	SecureCookies bool
}

// App is the console: tenants, Business Central, docker.
type App struct {
	Cfg      Config
	Store    *Store
	Settings *SettingsStore
	BC       *BC
	Docker   Docker
	Jobs     *Jobs

	// Swappable for tests.
	LookupHost func(ctx context.Context, host string) ([]string, error)
	HTTPSCheck func(ctx context.Context, url string) error
	Sleep      func(d time.Duration)
}

func NewApp(cfg Config, store *Store, settings *SettingsStore, bc *BC, d Docker) *App {
	return &App{Cfg: cfg, Store: store, Settings: settings, BC: bc, Docker: d, Jobs: NewJobs(),
		LookupHost: net.DefaultResolver.LookupHost, HTTPSCheck: httpsCheck, Sleep: time.Sleep}
}

func httpsCheck(ctx context.Context, url string) error {
	c := &http.Client{Timeout: 15 * time.Second}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("answered %d", resp.StatusCode)
	}
	return nil
}

// CurrentRelease is the release the workflow built last (<home>/releases/current).
func (a *App) CurrentRelease() string {
	b, err := os.ReadFile(filepath.Join(a.Cfg.Home, "releases", "current"))
	if err != nil {
		return ""
	}
	r := strings.TrimSpace(string(b))
	if !releaseRe.MatchString(r) {
		return ""
	}
	return r
}

var images = []string{"stockcount-api", "stockcount-web", "stockcount-proxy"}

// letsEncrypt: whether to ask acme-companion for a certificate.
func (a *App) letsEncrypt(ctx context.Context) bool {
	switch a.Cfg.LetsEncrypt {
	case "yes":
		return true
	case "no":
		return false
	}
	out, err := a.Docker.Run(ctx, nil, "ps", "--format", "{{.Image}}")
	return err == nil && (strings.Contains(out, "acme-companion") || strings.Contains(out, "letsencrypt-nginx-proxy-companion"))
}

// Publish creates or updates the tenant's stack on the current release. Returns ok,
// warning (up, but DNS/HTTPS not confirmed yet) or failed.
func (a *App) Publish(j *Job, slug string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	fail := func(f string, args ...any) string { j.Logf("✗ "+f, args...); return "failed" }

	t, err := a.Store.Get(slug)
	if err != nil {
		return fail("%v", err)
	}
	if err := t.ReadyToPublish(); err != nil {
		return fail("%v", err)
	}
	dir := a.Store.Dir(slug)
	domain := a.Store.Domain(*t)
	j.Logf("Publishing %s (%s) at https://%s", t.ClientName, Project(slug), domain)

	rel := a.CurrentRelease()
	if rel == "" {
		return fail("No StockCount release has been built on this box yet: run the release workflow (Actions → StockCount release).")
	}
	for _, img := range images {
		if _, err := a.Docker.Run(ctx, nil, "image", "inspect", "-f", "{{.Id}}", img+":"+rel); err != nil {
			return fail("Image %s:%s is missing on this box: run the release workflow again.", img, rel)
		}
	}
	j.Logf("Release %s", rel)
	if _, err := a.Docker.Run(ctx, nil, "network", "inspect", "-f", "{{.Name}}", a.Cfg.ProxyNetwork); err != nil {
		return fail("The docker network %q (nginx-proxy) is not on this box.", a.Cfg.ProxyNetwork)
	}
	if owner, err := a.domainOwner(ctx, domain, Project(slug)); err != nil {
		return fail("Checking who serves %s: %v", domain, err)
	} else if owner != "" {
		return fail("%s is already served by another stack on this box (%s). Take that one down first (for Maflam's old GitHub stack: move its data, then stop it), or pick another subdomain.", domain, owner)
	}
	le := a.letsEncrypt(ctx)
	if le {
		j.Logf("Certificate: acme-companion will request one for %s", domain)
	} else {
		j.Logf("Certificate: none requested (LETSENCRYPT=%s); HTTPS must be terminated elsewhere", a.Cfg.LetsEncrypt)
	}
	dnsOK := a.checkDNS(ctx, j, domain)

	settings, err := a.Settings.Get()
	if err != nil {
		return fail("Settings: %v", err)
	}
	clientID, secret, err := Credentials(t, settings)
	if err != nil {
		return fail("%v", err)
	}
	j.Logf("Business Central: tenant %s, environment %s, company %s", t.BC.TenantID, t.BC.Environment, t.BC.CompanyName)
	stores, err := a.BC.VantageCheck(ctx, t.BC.TenantID, t.BC.Environment, t.BC.CompanyID, clientID, secret)
	if err != nil {
		return fail("%v", err)
	}
	j.Logf("Vantage Retail answers: %d store(s)", len(stores))

	sec, err := EnsureSecrets(dir)
	if err != nil {
		return fail("Secrets: %v", err)
	}
	env, err := StackEnv(t, settings, sec, clientID, secret)
	if err != nil {
		return fail("%v", err)
	}
	compose, err := RenderCompose(slug, StackParams{Release: rel, Domain: domain, ProxyNetwork: a.Cfg.ProxyNetwork, LetsEncrypt: le})
	if err != nil {
		return fail("%v", err)
	}
	if err := WriteStack(dir, compose, renderEnv(env)); err != nil {
		return fail("Writing the stack: %v", err)
	}
	if out, err := a.Docker.Run(ctx, nil, composeArgs(slug, dir, "config", "--quiet")...); err != nil {
		return fail("The stack's compose file is not valid: %s", out)
	}
	j.Logf("Starting the containers…")
	if _, err := a.Docker.Run(ctx, func(l string) { j.Logf("  %s", l) },
		composeArgs(slug, dir, "up", "-d", "--remove-orphans")...); err != nil {
		return fail("docker compose up failed (see above)")
	}
	if err := a.waitHealthy(ctx, j, slug, dir); err != nil {
		return fail("%v", err)
	}
	info, err := a.systemInfo(ctx, slug, dir)
	if err != nil {
		return fail("%v", err)
	}
	if info.ERPBackend != "vantage" {
		return fail("The server is running ERP_BACKEND=%s, not vantage", info.ERPBackend)
	}
	j.Logf("Server up: %s, %s, features %s", info.ERPLabel, info.DeploymentName, strings.Join(info.Features, ", "))

	if t.AdminPwSetAt == nil {
		pw, err := a.setAdminPassword(ctx, slug, dir)
		if err != nil {
			return fail("Setting the portal admin password: %v", err)
		}
		j.Set("adminPassword", pw)
		j.Logf("Portal admin password set (shown once, below)")
	}

	now := time.Now().UTC()
	if _, err := a.Store.Update(slug, func(t *Tenant) error {
		t.Status, t.Release, t.PublishedAt = "published", rel, &now
		if t.AdminPwSetAt == nil && j.Snapshot().Result["adminPassword"] != "" {
			t.AdminPwSetAt = &now
		}
		return nil
	}); err != nil {
		return fail("Saving the client: %v", err)
	}

	url := "https://" + domain
	j.Set("url", url)
	if !le {
		j.Logf("✓ Published. Check %s once HTTPS is set up in front of it.", url)
		return "ok"
	}
	j.Logf("Checking %s (the first certificate can take a minute or two)…", url)
	var lastErr error
	for i := 0; i < 24; i++ {
		if lastErr = a.HTTPSCheck(ctx, url+"/api/v1/system/info"); lastErr == nil {
			j.Logf("✓ Published: %s answers over HTTPS", url)
			return "ok"
		}
		a.Sleep(5 * time.Second)
	}
	if !dnsOK {
		j.Logf("⚠ Published, but %s does not point at this box yet, so no certificate: %v", domain, lastErr)
	} else {
		j.Logf("⚠ Published, but %s did not answer over HTTPS yet (%v). acme-companion keeps trying; check again in a few minutes.", url, lastErr)
	}
	return "warning"
}

// domainOwner returns the compose project (or container) of another running container that
// nginx-proxy already routes the domain to — two would share the traffic.
func (a *App) domainOwner(ctx context.Context, domain, project string) (string, error) {
	ids, err := a.Docker.Run(ctx, nil, "ps", "-q")
	if err != nil {
		return "", errors.New(firstLine(ids))
	}
	list := strings.Fields(ids)
	if len(list) == 0 {
		return "", nil
	}
	args := append([]string{"inspect", "-f",
		`{{.Name}}|{{index .Config.Labels "com.docker.compose.project"}}|{{range .Config.Env}}{{.}};{{end}}`}, list...)
	out, err := a.Docker.Run(ctx, nil, args...)
	if err != nil {
		return "", errors.New(firstLine(out))
	}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 || parts[1] == project {
			continue
		}
		for _, kv := range strings.Split(parts[2], ";") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k != "VIRTUAL_HOST" {
				continue
			}
			for _, h := range strings.Split(v, ",") {
				if strings.EqualFold(strings.TrimSpace(h), domain) {
					if parts[1] != "" {
						return parts[1], nil
					}
					return strings.TrimPrefix(parts[0], "/"), nil
				}
			}
		}
	}
	return "", nil
}

func (a *App) checkDNS(ctx context.Context, j *Job, domain string) bool {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addrs, err := a.LookupHost(c, domain)
	if err != nil || len(addrs) == 0 {
		j.Logf("⚠ DNS: %s does not resolve yet. Point it (or *.%s) at this box with an A record, or use a name that already does.", domain, a.Cfg.BaseDomain)
		return false
	}
	if a.Cfg.PublicIP != "" {
		for _, ad := range addrs {
			if ad == a.Cfg.PublicIP {
				j.Logf("DNS: %s → %s", domain, ad)
				return true
			}
		}
		j.Logf("⚠ DNS: %s points at %s, not this box (%s): the certificate will fail until it does.",
			domain, strings.Join(addrs, ", "), a.Cfg.PublicIP)
		return false
	}
	j.Logf("DNS: %s → %s", domain, strings.Join(addrs, ", "))
	return true
}

func (a *App) waitHealthy(ctx context.Context, j *Job, slug, dir string) error {
	j.Logf("Waiting for the API to report healthy…")
	status := "missing"
	for i := 0; i < 60; i++ {
		id, _ := a.Docker.Run(ctx, nil, composeArgs(slug, dir, "ps", "-q", "stocktake-api")...)
		if id = strings.TrimSpace(id); id != "" {
			s, err := a.Docker.Run(ctx, nil, "inspect", "-f", "{{.State.Health.Status}}", id)
			if err == nil {
				status = strings.TrimSpace(s)
			}
			if status == "healthy" {
				j.Logf("API healthy")
				return nil
			}
		}
		a.Sleep(3 * time.Second)
	}
	j.Logf("API not healthy (%s). Last log lines:", status)
	out, _ := a.Docker.Run(ctx, nil, composeArgs(slug, dir, "logs", "--tail", "60", "stocktake-api")...)
	for _, l := range strings.Split(out, "\n") {
		j.Logf("  %s", l)
	}
	return errors.New("the API did not become healthy")
}

type systemInfo struct {
	ERPBackend     string   `json:"erp_backend"`
	ERPLabel       string   `json:"erp_label"`
	DeploymentName string   `json:"deployment_name"`
	Features       []string `json:"features"`
}

func (a *App) systemInfo(ctx context.Context, slug, dir string) (*systemInfo, error) {
	var last string
	for i := 0; i < 20; i++ {
		out, err := a.Docker.Run(ctx, nil, composeArgs(slug, dir, "exec", "-T", "stocktake-proxy",
			"wget", "-qO-", "http://127.0.0.1/api/v1/system/info")...)
		if err == nil {
			var info systemInfo
			if json.Unmarshal([]byte(out), &info) == nil && info.ERPBackend != "" {
				return &info, nil
			}
		}
		last = out
		a.Sleep(3 * time.Second)
	}
	return nil, fmt.Errorf("the stack's nginx did not answer /api/v1/system/info: %s", firstLine(last))
}

const pwAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"

func randomPassword(n int) string {
	b := make([]byte, n)
	for i := range b {
		k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(pwAlphabet))))
		b[i] = pwAlphabet[k.Int64()]
	}
	return string(b)
}

// setAdminPassword gives the portal's admin user (created by the server on first start
// with admin123) a random password, and returns it.
func (a *App) setAdminPassword(ctx context.Context, slug, dir string) (string, error) {
	pw := randomPassword(14)
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	sql := fmt.Sprintf("UPDATE admin_users SET password_hash = '%s' WHERE username = 'admin' RETURNING username", hash)
	out, err := a.Docker.Run(ctx, nil, composeArgs(slug, dir, "exec", "-T", "stocktake-db",
		"psql", "-U", "stocktake", "-d", "stocktake", "-v", "ON_ERROR_STOP=1", "-tA", "-c", sql)...)
	if err != nil {
		return "", fmt.Errorf("%s", firstLine(out))
	}
	if !strings.Contains(out, "admin") {
		return "", errors.New("the portal has no user called admin (was it renamed?)")
	}
	return pw, nil
}

// ResetAdminPassword is the console's "new admin password" action.
func (a *App) ResetAdminPassword(ctx context.Context, slug string) (string, error) {
	t, err := a.Store.Get(slug)
	if err != nil {
		return "", err
	}
	if t.Status != "published" {
		return "", errors.New("the client must be published and running")
	}
	pw, err := a.setAdminPassword(ctx, slug, a.Store.Dir(slug))
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	a.Store.Update(slug, func(t *Tenant) error { t.AdminPwSetAt = &now; return nil })
	return pw, nil
}

// PublishAll moves every published client to the current release, one after another.
func (a *App) PublishAll(j *Job) string {
	rel := a.CurrentRelease()
	list, err := a.Store.List()
	if err != nil {
		j.Logf("✗ %v", err)
		return "failed"
	}
	worst := "ok"
	n := 0
	for _, t := range list {
		if t.Status != "published" || t.Release == rel {
			continue
		}
		n++
		j.Logf("── %s (%s → %s)", t.ClientName, t.Release, rel)
		sub := &Job{}
		st := a.Publish(sub, t.Slug)
		for _, l := range sub.Snapshot().Lines {
			j.Logf("   %s", l[10:])
		}
		if st == "failed" {
			worst = "failed"
		} else if st == "warning" && worst == "ok" {
			worst = "warning"
		}
	}
	if n == 0 {
		j.Logf("Every published client is already on %s", rel)
	}
	return worst
}

// ── Day to day ──────────────────────────────────────────────────────────────

type ServiceState struct {
	Service string `json:"service"`
	State   string `json:"state"`
	Health  string `json:"health"`
	Status  string `json:"status"`
}

// Status lists the stack's containers.
func (a *App) Status(ctx context.Context, slug string) ([]ServiceState, error) {
	dir := a.Store.Dir(slug)
	if _, err := os.Stat(filepath.Join(dir, "stack", "docker-compose.yml")); err != nil {
		return []ServiceState{}, nil
	}
	out, err := a.Docker.Run(ctx, nil, composeArgs(slug, dir, "ps", "-a", "--format", "json")...)
	if err != nil {
		return nil, fmt.Errorf("%s", firstLine(out))
	}
	type row struct{ Service, State, Health, Status string }
	var rows []row
	out = strings.TrimSpace(out)
	if strings.HasPrefix(out, "[") {
		_ = json.Unmarshal([]byte(out), &rows)
	} else {
		for _, l := range strings.Split(out, "\n") {
			var r row
			if json.Unmarshal([]byte(l), &r) == nil && r.Service != "" {
				rows = append(rows, r)
			}
		}
	}
	res := []ServiceState{}
	for _, r := range rows {
		res = append(res, ServiceState{r.Service, r.State, r.Health, r.Status})
	}
	return res, nil
}

var logServices = map[string]bool{"stocktake-api": true, "stocktake-web": true, "stocktake-proxy": true,
	"stocktake-db": true, "stocktake-cache": true}

func (a *App) Logs(ctx context.Context, slug, service string) (string, error) {
	if !logServices[service] {
		return "", errors.New("unknown service")
	}
	out, err := a.Docker.Run(ctx, nil, composeArgs(slug, a.Store.Dir(slug), "logs", "--no-color", "--tail", "300", service)...)
	if err != nil {
		return "", fmt.Errorf("%s", firstLine(out))
	}
	return out, nil
}

// Stop / Start the stack (data kept).
func (a *App) Stop(ctx context.Context, slug string) error {
	if out, err := a.Docker.Run(ctx, nil, composeArgs(slug, a.Store.Dir(slug), "stop")...); err != nil {
		return fmt.Errorf("%s", firstLine(out))
	}
	_, err := a.Store.Update(slug, func(t *Tenant) error { t.Status = "stopped"; return nil })
	return err
}

func (a *App) Start(ctx context.Context, slug string) error {
	if out, err := a.Docker.Run(ctx, nil, composeArgs(slug, a.Store.Dir(slug), "up", "-d")...); err != nil {
		return fmt.Errorf("%s", firstLine(out))
	}
	_, err := a.Store.Update(slug, func(t *Tenant) error { t.Status = "published"; return nil })
	return err
}

// Remove takes the stack down. deleteData also deletes its database and the console's
// folder for the client (no way back).
func (a *App) Remove(ctx context.Context, slug string, deleteData bool) error {
	dir := a.Store.Dir(slug)
	if _, err := os.Stat(filepath.Join(dir, "stack", "docker-compose.yml")); err == nil {
		args := []string{"down", "--remove-orphans"}
		if deleteData {
			args = append(args, "--volumes")
		}
		if out, err := a.Docker.Run(ctx, nil, composeArgs(slug, dir, args...)...); err != nil {
			return fmt.Errorf("%s", firstLine(out))
		}
	}
	if deleteData {
		return a.Store.DeleteDir(slug)
	}
	_, err := a.Store.Update(slug, func(t *Tenant) error { t.Status = "removed"; return nil })
	return err
}
