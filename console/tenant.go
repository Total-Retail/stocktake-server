package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Tenant is one client's StockCount deployment: its own stack (database, cache, API, portal)
// on this box, reached at <Subdomain>.<base domain>.
type Tenant struct {
	Slug           string `json:"slug"`           // project name sc-<slug>; never changes
	ClientName     string `json:"clientName"`     // the customer, for the console
	DeploymentName string `json:"deploymentName"` // DEPLOYMENT_NAME: shown in the app and portal
	Subdomain      string `json:"subdomain"`      // <subdomain>.<base domain>
	// CustomDomain, when set, is the client's whole address instead of <subdomain>.<base>:
	// any name that already points at this box (e.g. stockcount.totalretailzw.com itself, or
	// <code>.72-60-20-70.sslip.io until DNS can be set).
	CustomDomain string `json:"customDomain,omitempty"`
	ERP          string `json:"erp"` // "vantage" (LS Central later)

	BC BCSettings `json:"bc"`

	// Optional overrides of the console defaults; empty = default.
	SMSBaseURL string `json:"smsBaseUrl,omitempty"`
	SMSSender  string `json:"smsSender,omitempty"`
	SMSAPIKey  string `json:"smsApiKey,omitempty"`

	// Tuning (server env); empty = the server's own default.
	Tuning map[string]string `json:"tuning,omitempty"`

	Status       string     `json:"status"` // draft | published | stopped | removed
	Release      string     `json:"release,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	PublishedAt  *time.Time `json:"publishedAt,omitempty"`
	AdminPwSetAt *time.Time `json:"adminPasswordSetAt,omitempty"`
}

// BCSettings is the Business Central connection (Vantage Retail on BC online).
// ClientID "" uses the console's default app registration.
type BCSettings struct {
	TenantID     string `json:"tenantId"`
	Environment  string `json:"environment"`
	CompanyID    string `json:"companyId"`
	CompanyName  string `json:"companyName"`
	ClientID     string `json:"clientId,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
}

// TuningKeys are the server settings a tenant may override (see docker-compose.yml).
var TuningKeys = []string{
	"OTP_EXPIRY_MINUTES", "OTP_MAX_REQUESTS", "COUNTER_TOKEN_HOURS", "ADMIN_TOKEN_HOURS",
	"DEVICE_TOKEN_DAYS", "VARIANCE_TOLERANCE_PCT", "RECEIPT_MAX_AGE_MINUTES", "RECEIPT_BLIND_CHECK",
}

var (
	slugRe   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,28}[a-z0-9])?$`)
	guidRe   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	tenantRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{1,99}$`) // GUID or contoso.onmicrosoft.com
	envRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,29}$`)
	numRe    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
)

// reserved subdomains: the console and anything that would confuse people.
var reserved = map[string]bool{"console": true, "www": true, "api": true, "admin": true, "mail": true}

// Validate checks what can be saved (a draft may lack the BC company).
func (t *Tenant) Validate() error {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if !slugRe.MatchString(t.Slug) {
		add("Code must be 1–30 lower-case letters, digits or dashes (not at either end)")
	}
	if t.CustomDomain != "" {
		if !domainRe.MatchString(t.CustomDomain) || len(t.CustomDomain) > 200 {
			add("Address %q is not a domain name (lower-case, e.g. stockcount.totalretailzw.com)", t.CustomDomain)
		}
	} else if !slugRe.MatchString(t.Subdomain) {
		add("Subdomain must be 1–30 lower-case letters, digits or dashes (not at either end)")
	} else if reserved[t.Subdomain] {
		add("Subdomain %q is reserved", t.Subdomain)
	}
	if strings.TrimSpace(t.ClientName) == "" {
		add("Client name is required")
	}
	if strings.TrimSpace(t.DeploymentName) == "" {
		add("Deployment name is required")
	}
	if t.ERP != "vantage" {
		add("Only Vantage (Business Central) is supported for now")
	}
	if t.BC.TenantID != "" && !tenantRe.MatchString(t.BC.TenantID) {
		add("Business Central tenant must be the tenant id (GUID) or its domain, e.g. contoso.onmicrosoft.com")
	}
	if t.BC.Environment != "" && !envRe.MatchString(t.BC.Environment) {
		add("Environment name is letters, digits, - and _ (e.g. Production)")
	}
	if t.BC.CompanyID != "" && !guidRe.MatchString(t.BC.CompanyID) {
		add("Company id must be the company's GUID (pick it from the list)")
	}
	if t.BC.ClientID != "" && !guidRe.MatchString(t.BC.ClientID) {
		add("Client id must be the app registration's GUID")
	}
	for k, v := range t.Tuning {
		if !contains(TuningKeys, k) {
			add("%s cannot be set here", k)
		} else if v != "" && !numRe.MatchString(v) {
			add("%s must be a number", k)
		}
	}
	for name, v := range map[string]string{
		"Client name": t.ClientName, "Deployment name": t.DeploymentName, "SMS base URL": t.SMSBaseURL,
		"SMS sender": t.SMSSender, "SMS API key": t.SMSAPIKey, "Client secret": t.BC.ClientSecret,
		"Company name": t.BC.CompanyName,
	} {
		if strings.ContainsAny(v, "'\n\r") {
			add("%s cannot contain a quote or a line break", name)
		}
		if len(v) > 200 {
			add("%s is too long", name)
		}
	}
	if len(errs) > 0 {
		return &ValidationError{errs}
	}
	return nil
}

// ReadyToPublish is Validate plus everything a stack needs.
func (t *Tenant) ReadyToPublish() error {
	if err := t.Validate(); err != nil {
		return err
	}
	var errs []string
	if t.BC.TenantID == "" || t.BC.Environment == "" || t.BC.CompanyID == "" {
		errs = append(errs, "Pick the Business Central tenant, environment and company first")
	}
	if len(errs) > 0 {
		return &ValidationError{errs}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string { return strings.Join(e.Problems, "; ") }

// View is a tenant as the API shows it: no secrets.
type TenantView struct {
	Tenant
	Domain          string `json:"domain"`
	URL             string `json:"url"`
	ClientSecretSet bool   `json:"clientSecretSet"`
	SMSAPIKeySet    bool   `json:"smsApiKeySet"`
	UsesDefaultApp  bool   `json:"usesDefaultApp"`
}

func (s *Store) View(t Tenant) TenantView {
	v := TenantView{Tenant: t, Domain: s.Domain(t), ClientSecretSet: t.BC.ClientSecret != "",
		SMSAPIKeySet: t.SMSAPIKey != "", UsesDefaultApp: t.BC.ClientID == ""}
	v.URL = "https://" + v.Domain
	v.BC.ClientSecret = ""
	v.SMSAPIKey = ""
	return v
}

// ── Store: one folder per tenant under <home>/tenants ───────────────────────

var ErrNotFound = errors.New("no such client")
var ErrExists = errors.New("a client with that code already exists")

type Store struct {
	home       string
	baseDomain string
	// reservedDomains are names no client may take (the console's own).
	reservedDomains map[string]bool
	mu              sync.Mutex
}

func NewStore(home, baseDomain string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(home, "tenants"), 0o700); err != nil {
		return nil, err
	}
	return &Store{home: home, baseDomain: baseDomain}, nil
}

// Domain is the client's address: its own full domain, else <subdomain>.<base domain>.
func (s *Store) Domain(t Tenant) string {
	if t.CustomDomain != "" {
		return t.CustomDomain
	}
	return t.Subdomain + "." + s.baseDomain
}

// Reserve keeps a name (the console's) away from clients.
func (s *Store) Reserve(domain string) {
	if s.reservedDomains == nil {
		s.reservedDomains = map[string]bool{}
	}
	s.reservedDomains[domain] = true
}
func (s *Store) Dir(slug string) string { return filepath.Join(s.home, "tenants", slug) }

func (s *Store) List() ([]Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

func (s *Store) listLocked() ([]Tenant, error) {
	entries, err := os.ReadDir(filepath.Join(s.home, "tenants"))
	if err != nil {
		return nil, err
	}
	out := []Tenant{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		t, err := s.readLocked(e.Name())
		if err != nil {
			continue
		}
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *Store) Get(slug string) (*Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLocked(slug)
}

func (s *Store) readLocked(slug string) (*Tenant, error) {
	if !slugRe.MatchString(slug) {
		return nil, ErrNotFound
	}
	b, err := os.ReadFile(filepath.Join(s.Dir(slug), "tenant.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var t Tenant
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// Create saves a new tenant; the code and the subdomain must be unused.
func (s *Store) Create(t Tenant) (*Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if _, err := s.readLocked(t.Slug); err == nil {
		return nil, ErrExists
	}
	if err := s.domainFreeLocked(&t); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	t.Status, t.CreatedAt, t.UpdatedAt = "draft", now, now
	if err := os.MkdirAll(s.Dir(t.Slug), 0o700); err != nil {
		return nil, err
	}
	return &t, s.writeLocked(&t)
}

// domainFreeLocked: no other client (not taken down) has the same address, and it is not the console's.
func (s *Store) domainFreeLocked(t *Tenant) error {
	d := s.Domain(*t)
	if s.reservedDomains[d] {
		return &ValidationError{[]string{fmt.Sprintf("%s is the console's own address", d)}}
	}
	list, err := s.listLocked()
	if err != nil {
		return err
	}
	for _, o := range list {
		if o.Slug != t.Slug && s.Domain(o) == d && o.Status != "removed" {
			return &ValidationError{[]string{fmt.Sprintf("%s is already used by %s", d, o.ClientName)}}
		}
	}
	return nil
}

// Update applies fn to the stored tenant and saves it (validated).
func (s *Store) Update(slug string, fn func(t *Tenant) error) (*Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.readLocked(slug)
	if err != nil {
		return nil, err
	}
	if err := fn(t); err != nil {
		return nil, err
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if err := s.domainFreeLocked(t); err != nil {
		return nil, err
	}
	t.UpdatedAt = time.Now().UTC()
	return t, s.writeLocked(t)
}

func (s *Store) writeLocked(t *Tenant) error {
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.Dir(t.Slug), "tenant.json"), b, 0o600)
}

// DeleteDir removes everything the console keeps for the tenant.
func (s *Store) DeleteDir(slug string) error {
	if !slugRe.MatchString(slug) {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.RemoveAll(s.Dir(slug))
}

func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
