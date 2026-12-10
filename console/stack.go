package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/template"
)

// A tenant's stack lives in <home>/tenants/<slug>/stack: docker-compose.yml and .env,
// written on every publish, plus secrets.env (database, cache, JWT, OTP), generated
// once and never changed — the database keeps its password.

var releaseRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var netRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// Project is the docker compose project of a tenant.
func Project(slug string) string { return "sc-" + slug }

var secretNames = []string{"DB_PASSWORD", "REDIS_PASSWORD", "JWT_SECRET", "OTP_SECRET"}

func randomSecret(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	// URL-safe without padding: no quotes, no $ (compose would interpolate it).
	return base64.RawURLEncoding.EncodeToString(b)
}

// EnsureSecrets reads secrets.env, adding any that are missing. Returns them.
func EnsureSecrets(dir string) (map[string]string, error) {
	path := filepath.Join(dir, "secrets.env")
	sec, err := readEnvFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if sec == nil {
		sec = map[string]string{}
	}
	changed := false
	for _, k := range secretNames {
		if sec[k] == "" {
			sec[k] = randomSecret(32)
			changed = true
		}
	}
	if changed {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := writeFileAtomic(path, renderEnv(sec), 0o600); err != nil {
			return nil, err
		}
	}
	return sec, nil
}

func readEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[k] = strings.Trim(v, "'")
	}
	return out, sc.Err()
}

// renderEnv writes KEY='value' lines (single quotes: compose takes the value as it is).
func renderEnv(m map[string]string) []byte {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	for _, k := range keys {
		fmt.Fprintf(&b, "%s='%s'\n", k, m[k])
	}
	return b.Bytes()
}

// StackEnv is everything the stack's .env holds.
func StackEnv(t *Tenant, s Settings, sec map[string]string, clientID, secret string) (map[string]string, error) {
	env := map[string]string{}
	for k, v := range sec {
		env[k] = v
	}
	pick := func(own, def string) string {
		if own != "" {
			return own
		}
		return def
	}
	env["ERP_BACKEND"] = "vantage"
	env["DEPLOYMENT_NAME"] = t.DeploymentName
	env["VANTAGE_TENANT_ID"] = t.BC.TenantID
	env["VANTAGE_ENVIRONMENT"] = t.BC.Environment
	env["VANTAGE_COMPANY_ID"] = t.BC.CompanyID
	env["VANTAGE_CLIENT_ID"] = clientID
	env["VANTAGE_CLIENT_SECRET"] = secret
	env["SMS_BASE_URL"] = pick(t.SMSBaseURL, s.SMSBaseURL)
	env["SMS_SENDER"] = pick(t.SMSSender, s.SMSSender)
	env["SMS_API_KEY"] = pick(t.SMSAPIKey, s.SMSAPIKey)
	for _, k := range TuningKeys {
		if v := t.Tuning[k]; v != "" {
			env[k] = v
		}
	}
	for k, v := range env {
		if strings.ContainsAny(v, "'\n\r") {
			return nil, fmt.Errorf("%s contains a quote or a line break, which the stack's .env cannot hold", k)
		}
	}
	return env, nil
}

// StackParams are the values the compose file is rendered with (all validated: they go
// into YAML as they are).
type StackParams struct {
	Release      string
	Domain       string
	ProxyNetwork string
	LetsEncrypt  bool
	TuningKeys   []string
}

// The stack is the StockCount docker-compose.yml with prebuilt images (stockcount-*:<release>,
// built on the box by the release workflow), no fixed container names or ports, and the
// proxy on the box's nginx-proxy network: VIRTUAL_HOST routes the subdomain to it and
// LETSENCRYPT_HOST makes acme-companion fetch and renew its certificate.
var composeTmpl = template.Must(template.New("compose").Parse(`# Written by the StockCount Tenant Console on every publish; edits are overwritten.
name: {{.Project}}
services:
  stocktake-db:
    image: postgres:15-alpine
    restart: unless-stopped
    environment:
      POSTGRES_DB: stocktake
      POSTGRES_USER: stocktake
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes:
      - db_data:/var/lib/postgresql/data
    networks: [internal]
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U stocktake"]
      interval: 10s
      timeout: 5s
      retries: 10
      start_period: 30s

  stocktake-cache:
    image: redis:7-alpine
    restart: unless-stopped
    command: redis-server --requirepass ${REDIS_PASSWORD}
    volumes:
      - cache_data:/data
    networks: [internal]
    healthcheck:
      test: ["CMD", "redis-cli", "-a", "${REDIS_PASSWORD}", "ping"]
      interval: 10s
      timeout: 5s
      retries: 10
      start_period: 20s

  stocktake-api:
    image: stockcount-api:{{.Release}}
    restart: unless-stopped
    depends_on:
      stocktake-db: {condition: service_healthy}
      stocktake-cache: {condition: service_healthy}
    environment:
      SERVER_ADDR: ":8080"
      DATABASE_URL: "postgres://stocktake:${DB_PASSWORD}@stocktake-db:5432/stocktake?sslmode=disable"
      REDIS_URL: "redis://:${REDIS_PASSWORD}@stocktake-cache:6379"
      JWT_SECRET: ${JWT_SECRET}
      OTP_SECRET: ${OTP_SECRET}
      SMS_BASE_URL: ${SMS_BASE_URL:-}
      SMS_API_KEY: ${SMS_API_KEY:-}
      SMS_SENDER: ${SMS_SENDER:-}
      ERP_BACKEND: vantage
      DEPLOYMENT_NAME: ${DEPLOYMENT_NAME}
      VANTAGE_TENANT_ID: ${VANTAGE_TENANT_ID}
      VANTAGE_ENVIRONMENT: ${VANTAGE_ENVIRONMENT}
      VANTAGE_COMPANY_ID: ${VANTAGE_COMPANY_ID}
      VANTAGE_CLIENT_ID: ${VANTAGE_CLIENT_ID}
      VANTAGE_CLIENT_SECRET: ${VANTAGE_CLIENT_SECRET}
{{- range .TuningKeys}}
      {{.}}: ${ {{- .}}:-}
{{- end}}
    networks: [internal]
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://localhost:8080/health || exit 1"]
      interval: 15s
      timeout: 5s
      retries: 5
      start_period: 30s

  stocktake-web:
    image: stockcount-web:{{.Release}}
    restart: unless-stopped
    depends_on:
      stocktake-api: {condition: service_healthy}
    networks: [internal]
    healthcheck:
      test: ["CMD", "node", "-e", "require('http').get('http://localhost:3000/',function(r){process.exit(r.statusCode>=500?1:0)}).on('error',function(){process.exit(1)})"]
      interval: 15s
      timeout: 10s
      retries: 5
      start_period: 60s

  stocktake-proxy:
    image: stockcount-proxy:{{.Release}}
    restart: unless-stopped
    depends_on:
      stocktake-api: {condition: service_healthy}
      stocktake-web: {condition: service_healthy}
    environment:
      VIRTUAL_HOST: "{{.Domain}}"
      VIRTUAL_PORT: "80"
{{- if .LetsEncrypt}}
      LETSENCRYPT_HOST: "{{.Domain}}"
{{- else}}
      HTTPS_METHOD: "nohttps"
{{- end}}
    networks: [internal, edge]

volumes:
  db_data:
  cache_data:

networks:
  internal: {}
  edge:
    external: true
    name: "{{.ProxyNetwork}}"
`))

// RenderCompose renders the stack's compose file.
func RenderCompose(slug string, p StackParams) ([]byte, error) {
	if !releaseRe.MatchString(p.Release) {
		return nil, fmt.Errorf("bad release tag %q", p.Release)
	}
	if !netRe.MatchString(p.ProxyNetwork) {
		return nil, fmt.Errorf("bad proxy network %q", p.ProxyNetwork)
	}
	if !domainRe.MatchString(p.Domain) {
		return nil, fmt.Errorf("bad domain %q", p.Domain)
	}
	p.TuningKeys = TuningKeys
	var b bytes.Buffer
	err := composeTmpl.Execute(&b, struct {
		StackParams
		Project string
	}{p, Project(slug)})
	return b.Bytes(), err
}

var domainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// WriteStack writes stack/docker-compose.yml and stack/.env.
func WriteStack(dir string, compose, env []byte) error {
	sd := filepath.Join(dir, "stack")
	if err := os.MkdirAll(sd, 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(sd, ".env"), env, 0o600); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(sd, "docker-compose.yml"), compose, 0o600)
}
