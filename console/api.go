package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string, problems ...string) {
	body := map[string]any{"error": msg}
	if len(problems) > 0 {
		body["problems"] = problems
	}
	writeJSON(w, status, body)
}

func (a *App) fail(w http.ResponseWriter, err error) {
	var ve *ValidationError
	var be *BCError
	switch {
	case errors.As(err, &ve):
		writeErr(w, http.StatusBadRequest, ve.Error(), ve.Problems...)
	case errors.As(err, &be):
		writeErr(w, http.StatusUnprocessableEntity, be.Message)
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrExists), errors.Is(err, ErrBusy):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return false
	}
	return true
}

// Routes are the console's API (all JSON, under /api, signed in).
func (a *App) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/login", a.handleLogin)
	mux.HandleFunc("POST /api/logout", a.handleLogout)
	mux.HandleFunc("GET /api/setup", a.handleSetupState)
	mux.HandleFunc("POST /api/setup", a.handleSetup)
	api := http.NewServeMux()
	api.HandleFunc("GET /api/me", a.me)
	api.HandleFunc("GET /api/settings", a.getSettings)
	api.HandleFunc("PUT /api/settings", a.putSettings)
	api.HandleFunc("POST /api/bc/companies", a.bcCompanies)
	api.HandleFunc("POST /api/bc/check", a.bcCheck)
	api.HandleFunc("GET /api/tenants", a.listTenants)
	api.HandleFunc("POST /api/tenants", a.createTenant)
	api.HandleFunc("GET /api/tenants/{slug}", a.getTenant)
	api.HandleFunc("PUT /api/tenants/{slug}", a.updateTenant)
	api.HandleFunc("POST /api/tenants/{slug}/publish", a.publish)
	api.HandleFunc("POST /api/tenants/{slug}/stop", a.stop)
	api.HandleFunc("POST /api/tenants/{slug}/start", a.start)
	api.HandleFunc("POST /api/tenants/{slug}/remove", a.remove)
	api.HandleFunc("POST /api/tenants/{slug}/admin-password", a.adminPassword)
	api.HandleFunc("GET /api/tenants/{slug}/status", a.status)
	api.HandleFunc("GET /api/tenants/{slug}/logs", a.logs)
	api.HandleFunc("POST /api/publish-all", a.publishAll)
	api.HandleFunc("GET /api/jobs/{id}", a.getJob)
	mux.Handle("/api/", a.requireAuth(api))
}

func (a *App) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"user": a.sessionUser(r), "baseDomain": a.Cfg.BaseDomain, "proxyNetwork": a.Cfg.ProxyNetwork,
		"publicIp": a.Cfg.PublicIP, "currentRelease": a.CurrentRelease(), "tuningKeys": TuningKeys,
		"consoleDomain": a.Cfg.ConsoleDomain,
	})
}

func (a *App) getSettings(w http.ResponseWriter, r *http.Request) {
	s, err := a.Settings.Get()
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.View())
}

func (a *App) putSettings(w http.ResponseWriter, r *http.Request) {
	var in SettingsInput
	if !decode(w, r, &in) {
		return
	}
	s, err := a.Settings.Update(in)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.View())
}

// bcInput: the connection being tried. With slug and no client id, the client's saved
// registration (or the default) is used, so a secret never has to be typed twice.
type bcInput struct {
	Slug         string `json:"slug"`
	TenantID     string `json:"tenantId"`
	Environment  string `json:"environment"`
	CompanyID    string `json:"companyId"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

func (a *App) bcCreds(in *bcInput) (string, string, error) {
	in.TenantID, in.Environment = strings.TrimSpace(in.TenantID), strings.TrimSpace(in.Environment)
	if !tenantRe.MatchString(in.TenantID) {
		return "", "", &ValidationError{[]string{"Enter the Business Central tenant id (GUID) or domain"}}
	}
	if !envRe.MatchString(in.Environment) {
		return "", "", &ValidationError{[]string{"Enter the environment name (e.g. Production)"}}
	}
	s, err := a.Settings.Get()
	if err != nil {
		return "", "", err
	}
	t := &Tenant{BC: BCSettings{ClientID: strings.TrimSpace(in.ClientID), ClientSecret: in.ClientSecret}}
	if in.Slug != "" {
		if saved, err := a.Store.Get(in.Slug); err == nil {
			if t.BC.ClientID == "" {
				t.BC.ClientID = saved.BC.ClientID
			}
			if t.BC.ClientSecret == "" && t.BC.ClientID == saved.BC.ClientID {
				t.BC.ClientSecret = saved.BC.ClientSecret
			}
		}
	}
	if t.BC.ClientID != "" && !guidRe.MatchString(t.BC.ClientID) {
		return "", "", &ValidationError{[]string{"Client id must be the app registration's GUID"}}
	}
	id, sec, err := Credentials(t, s)
	if err != nil {
		return "", "", &BCError{err.Error()}
	}
	return id, sec, nil
}

func (a *App) bcCompanies(w http.ResponseWriter, r *http.Request) {
	var in bcInput
	if !decode(w, r, &in) {
		return
	}
	id, sec, err := a.bcCreds(&in)
	if err != nil {
		a.fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	list, err := a.BC.Companies(ctx, in.TenantID, in.Environment, id, sec)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"companies": list, "clientId": id})
}

func (a *App) bcCheck(w http.ResponseWriter, r *http.Request) {
	var in bcInput
	if !decode(w, r, &in) {
		return
	}
	id, sec, err := a.bcCreds(&in)
	if err != nil {
		a.fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	stores, err := a.BC.VantageCheck(ctx, in.TenantID, in.Environment, in.CompanyID, id, sec)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stores": stores})
}

func (a *App) listTenants(w http.ResponseWriter, r *http.Request) {
	list, err := a.Store.List()
	if err != nil {
		a.fail(w, err)
		return
	}
	out := make([]TenantView, 0, len(list))
	for _, t := range list {
		out = append(out, a.Store.View(t))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) tenantResponse(w http.ResponseWriter, status int, t *Tenant) {
	v := a.Store.View(*t)
	var job any
	if j := a.Jobs.Latest(t.Slug); j != nil {
		s := j.Snapshot()
		s.Lines = nil
		s.Result = nil
		job = s
	}
	writeJSON(w, status, map[string]any{"tenant": v, "lastJob": job, "busy": a.Jobs.Busy(t.Slug)})
}

// TenantInput is what the console sends: every field optional on update (nil = keep);
// a secret "" keeps the saved one, "-" clears it.
type TenantInput struct {
	Slug           *string           `json:"slug"`
	ClientName     *string           `json:"clientName"`
	DeploymentName *string           `json:"deploymentName"`
	Subdomain      *string           `json:"subdomain"`
	CustomDomain   *string           `json:"customDomain"`
	TenantID       *string           `json:"tenantId"`
	Environment    *string           `json:"environment"`
	CompanyID      *string           `json:"companyId"`
	CompanyName    *string           `json:"companyName"`
	ClientID       *string           `json:"clientId"`
	ClientSecret   *string           `json:"clientSecret"`
	SMSBaseURL     *string           `json:"smsBaseUrl"`
	SMSSender      *string           `json:"smsSender"`
	SMSAPIKey      *string           `json:"smsApiKey"`
	Tuning         map[string]string `json:"tuning"`
}

// A changed subdomain takes effect at the next publish.
func (in TenantInput) apply(t *Tenant) error {
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = strings.TrimSpace(*src)
		}
	}
	secret := func(dst *string, src *string) {
		switch {
		case src == nil, *src == "":
		case *src == "-":
			*dst = ""
		default:
			*dst = strings.TrimSpace(*src)
		}
	}
	set(&t.ClientName, in.ClientName)
	set(&t.DeploymentName, in.DeploymentName)
	if in.Subdomain != nil {
		t.Subdomain = strings.ToLower(strings.TrimSpace(*in.Subdomain))
	}
	if in.CustomDomain != nil {
		d := strings.ToLower(strings.TrimSpace(*in.CustomDomain))
		d = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(d, "https://"), "http://"), "/")
		t.CustomDomain = d
	}
	oldClient := t.BC.ClientID
	set(&t.BC.TenantID, in.TenantID)
	set(&t.BC.Environment, in.Environment)
	set(&t.BC.CompanyID, in.CompanyID)
	set(&t.BC.CompanyName, in.CompanyName)
	set(&t.BC.ClientID, in.ClientID)
	if t.BC.ClientID != oldClient && (in.ClientSecret == nil || *in.ClientSecret == "") {
		t.BC.ClientSecret = "" // a secret belongs to its app registration
	}
	secret(&t.BC.ClientSecret, in.ClientSecret)
	set(&t.SMSBaseURL, in.SMSBaseURL)
	set(&t.SMSSender, in.SMSSender)
	secret(&t.SMSAPIKey, in.SMSAPIKey)
	if in.Tuning != nil {
		t.Tuning = map[string]string{}
		for k, v := range in.Tuning {
			if v = strings.TrimSpace(v); v != "" {
				t.Tuning[k] = v
			}
		}
	}
	return nil
}

func (a *App) createTenant(w http.ResponseWriter, r *http.Request) {
	var in TenantInput
	if !decode(w, r, &in) {
		return
	}
	t := Tenant{ERP: "vantage"}
	if in.Slug != nil {
		t.Slug = strings.ToLower(strings.TrimSpace(*in.Slug))
	}
	in.apply(&t)
	if t.Subdomain == "" {
		t.Subdomain = t.Slug
	}
	out, err := a.Store.Create(t)
	if err != nil {
		a.fail(w, err)
		return
	}
	a.tenantResponse(w, http.StatusCreated, out)
}

func (a *App) getTenant(w http.ResponseWriter, r *http.Request) {
	t, err := a.Store.Get(r.PathValue("slug"))
	if err != nil {
		a.fail(w, err)
		return
	}
	a.tenantResponse(w, http.StatusOK, t)
}

func (a *App) updateTenant(w http.ResponseWriter, r *http.Request) {
	var in TenantInput
	if !decode(w, r, &in) {
		return
	}
	slug := r.PathValue("slug")
	if a.Jobs.Busy(slug) {
		a.fail(w, ErrBusy)
		return
	}
	t, err := a.Store.Update(slug, func(t *Tenant) error { return in.apply(t) })
	if err != nil {
		a.fail(w, err)
		return
	}
	a.tenantResponse(w, http.StatusOK, t)
}

func (a *App) startJob(w http.ResponseWriter, kind, slug string, fn func(j *Job) string) {
	j, err := a.Jobs.Start(kind, slug, fn)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"jobId": j.ID})
}

func (a *App) publish(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	t, err := a.Store.Get(slug)
	if err != nil {
		a.fail(w, err)
		return
	}
	if err := t.ReadyToPublish(); err != nil {
		a.fail(w, err)
		return
	}
	a.startJob(w, "publish", slug, func(j *Job) string { return a.Publish(j, slug) })
}

func (a *App) publishAll(w http.ResponseWriter, r *http.Request) {
	if a.CurrentRelease() == "" {
		writeErr(w, http.StatusConflict, "No release has been built on this box yet.")
		return
	}
	a.startJob(w, "update-all", "", a.PublishAll)
}

func (a *App) simple(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, slug string) error) {
	slug := r.PathValue("slug")
	if _, err := a.Store.Get(slug); err != nil {
		a.fail(w, err)
		return
	}
	if a.Jobs.Busy(slug) {
		a.fail(w, ErrBusy)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if err := fn(ctx, slug); err != nil {
		a.fail(w, err)
		return
	}
	if t, err := a.Store.Get(slug); err == nil {
		a.tenantResponse(w, http.StatusOK, t)
	} else {
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
	}
}

func (a *App) stop(w http.ResponseWriter, r *http.Request)  { a.simple(w, r, a.Stop) }
func (a *App) start(w http.ResponseWriter, r *http.Request) { a.simple(w, r, a.Start) }

func (a *App) remove(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DeleteData bool   `json:"deleteData"`
		Confirm    string `json:"confirm"`
	}
	if !decode(w, r, &in) {
		return
	}
	slug := r.PathValue("slug")
	if in.Confirm != slug {
		writeErr(w, http.StatusBadRequest, "Type the client's code to confirm.")
		return
	}
	a.simple(w, r, func(ctx context.Context, slug string) error { return a.Remove(ctx, slug, in.DeleteData) })
}

func (a *App) adminPassword(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if a.Jobs.Busy(slug) {
		a.fail(w, ErrBusy)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	pw, err := a.ResetAdminPassword(ctx, slug)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"username": "admin", "password": pw})
}

func (a *App) status(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, err := a.Store.Get(slug); err != nil {
		a.fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	st, err := a.Status(ctx, slug)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": st})
}

func (a *App) logs(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, err := a.Store.Get(slug); err != nil {
		a.fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out, err := a.Logs(ctx, slug, r.URL.Query().Get("service"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"logs": out})
}

func (a *App) getJob(w http.ResponseWriter, r *http.Request) {
	j := a.Jobs.Get(r.PathValue("id"))
	if j == nil {
		writeErr(w, http.StatusNotFound, "no such job (finished jobs are kept for an hour)")
		return
	}
	writeJSON(w, http.StatusOK, j.Snapshot())
}
