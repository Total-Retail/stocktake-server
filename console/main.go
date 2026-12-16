// Command stockcount-console is the StockCount Tenant Console: it creates a client
// (tenant), connects it to their Business Central (Vantage Retail), and publishes their
// own StockCount stack on this box at <subdomain>.<base domain>, behind nginx-proxy with
// a Let's Encrypt certificate from acme-companion.
package main

import (
	"crypto/rand"
	"embed"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

//go:embed web
var webFS embed.FS

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func main() {
	// stockcount-console hash-password: reads a password on stdin, prints its bcrypt hash
	// (for CONSOLE_ADMIN_PASSWORD_HASH).
	if len(os.Args) > 1 && os.Args[1] == "hash-password" {
		pw, _ := io.ReadAll(io.LimitReader(os.Stdin, 200))
		p := strings.TrimRight(string(pw), "\r\n")
		if len(p) < 12 {
			log.Fatal("use at least 12 characters")
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(p), 12)
		if err != nil {
			log.Fatal(err)
		}
		os.Stdout.WriteString(string(hash) + "\n")
		return
	}
	cfg := Config{
		Home:          env("CONSOLE_HOME", "/srv/stockcount"),
		BaseDomain:    strings.ToLower(env("BASE_DOMAIN", "stockcount.totalretailzw.com")),
		ProxyNetwork:  env("PROXY_NETWORK", "nginx-proxy"),
		LetsEncrypt:   env("LETSENCRYPT", "auto"),
		PublicIP:      env("PUBLIC_IP", ""),
		ConsoleDomain: strings.ToLower(env("CONSOLE_DOMAIN", "")),
		AdminUser:     env("CONSOLE_ADMIN_USER", "admin"),
		AdminHash:     env("CONSOLE_ADMIN_PASSWORD_HASH", ""),
		Addr:          env("CONSOLE_ADDR", ":8090"),
		SecureCookies: env("SECURE_COOKIES", "true") == "true",
	}
	if cfg.AdminHash != "" && !strings.HasPrefix(cfg.AdminHash, "$2") {
		log.Fatal("CONSOLE_ADMIN_PASSWORD_HASH must be a bcrypt hash (see deploy/console/README.md)")
	}
	if cfg.AdminHash == "" {
		cfg.AdminHash = LoadAdminHash(cfg.Home)
	}
	if cfg.AdminHash == "" {
		log.Printf("No console password yet: the first person to open the console sets it.")
	}
	if !domainRe.MatchString(cfg.BaseDomain) {
		log.Fatalf("BASE_DOMAIN %q is not a domain", cfg.BaseDomain)
	}
	if !netRe.MatchString(cfg.ProxyNetwork) {
		log.Fatalf("PROXY_NETWORK %q is not a docker network name", cfg.ProxyNetwork)
	}
	if k := os.Getenv("SESSION_KEY"); len(k) >= 32 {
		cfg.SessionKey = []byte(k)
	} else {
		// Sessions then end when the console restarts.
		cfg.SessionKey = make([]byte, 32)
		rand.Read(cfg.SessionKey)
	}
	if cfg.ConsoleDomain == "" {
		cfg.ConsoleDomain = "console." + cfg.BaseDomain
	}
	store, err := NewStore(cfg.Home, cfg.BaseDomain)
	if err != nil {
		log.Fatal(err)
	}
	store.Reserve(cfg.ConsoleDomain)
	bc := NewBC()
	// Test only: point the console at a fake Entra / Business Central.
	bc.LoginBase = env("BC_LOGIN_BASE", bc.LoginBase)
	bc.APIBase = env("BC_API_BASE", bc.APIBase)
	app := NewApp(cfg, store, NewSettingsStore(cfg.Home), bc, CLI{Bin: env("DOCKER_BIN", "docker")})

	srv := &http.Server{Addr: cfg.Addr, Handler: Handler(app), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("StockCount Tenant Console on %s (clients at *.%s, network %s)", cfg.Addr, cfg.BaseDomain, cfg.ProxyNetwork)
	log.Fatal(srv.ListenAndServe())
}

// Handler is the whole console: the API, /health and the page.
func Handler(app *App) http.Handler {
	mux := http.NewServeMux()
	app.Routes(mux)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	static, _ := fs.Sub(webFS, "web")
	mux.Handle("/", securityHeaders(http.FileServerFS(static)))
	return mux
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:")
		h.ServeHTTP(w, r)
	})
}
