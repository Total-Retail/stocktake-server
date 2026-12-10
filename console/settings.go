package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Settings are the console's defaults for every client, kept in <home>/settings.json (0600).
type Settings struct {
	// The Total Retail app registration used when a client has none of its own. It must be
	// consented in the client's Entra tenant and added in their Business Central (Microsoft
	// Entra Applications, permission set Vantage Retail - All).
	DefaultClientID     string `json:"defaultClientId"`
	DefaultClientSecret string `json:"defaultClientSecret,omitempty"`
	SMSBaseURL          string `json:"smsBaseUrl"`
	SMSSender           string `json:"smsSender"`
	SMSAPIKey           string `json:"smsApiKey,omitempty"`
}

type SettingsView struct {
	DefaultClientID        string `json:"defaultClientId"`
	DefaultClientSecretSet bool   `json:"defaultClientSecretSet"`
	SMSBaseURL             string `json:"smsBaseUrl"`
	SMSSender              string `json:"smsSender"`
	SMSAPIKeySet           bool   `json:"smsApiKeySet"`
}

func (s Settings) View() SettingsView {
	return SettingsView{s.DefaultClientID, s.DefaultClientSecret != "", s.SMSBaseURL, s.SMSSender, s.SMSAPIKey != ""}
}

type SettingsStore struct {
	path string
	mu   sync.Mutex
}

func NewSettingsStore(home string) *SettingsStore {
	return &SettingsStore{path: filepath.Join(home, "settings.json")}
}

func (s *SettingsStore) Get() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Settings
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(b, &out)
}

// SettingsInput: nil = unchanged; a secret "" clears it.
type SettingsInput struct {
	DefaultClientID     *string `json:"defaultClientId"`
	DefaultClientSecret *string `json:"defaultClientSecret"`
	SMSBaseURL          *string `json:"smsBaseUrl"`
	SMSSender           *string `json:"smsSender"`
	SMSAPIKey           *string `json:"smsApiKey"`
}

func (s *SettingsStore) Update(in SettingsInput) (Settings, error) {
	cur, err := s.Get()
	if err != nil {
		return cur, err
	}
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = strings.TrimSpace(*src)
		}
	}
	set(&cur.DefaultClientID, in.DefaultClientID)
	set(&cur.DefaultClientSecret, in.DefaultClientSecret)
	set(&cur.SMSBaseURL, in.SMSBaseURL)
	set(&cur.SMSSender, in.SMSSender)
	set(&cur.SMSAPIKey, in.SMSAPIKey)
	var probs []string
	if cur.DefaultClientID != "" && !guidRe.MatchString(cur.DefaultClientID) {
		probs = append(probs, "Default client id must be the app registration's GUID")
	}
	for _, v := range []string{cur.DefaultClientSecret, cur.SMSBaseURL, cur.SMSSender, cur.SMSAPIKey} {
		if strings.ContainsAny(v, "'\n\r") {
			probs = append(probs, "Values cannot contain a quote or a line break")
			break
		}
	}
	if len(probs) > 0 {
		return cur, &ValidationError{probs}
	}
	b, _ := json.MarshalIndent(cur, "", "  ")
	s.mu.Lock()
	defer s.mu.Unlock()
	return cur, writeFileAtomic(s.path, b, 0o600)
}

// Credentials returns the app registration for a tenant: its own, else the default.
func Credentials(t *Tenant, s Settings) (clientID, secret string, err error) {
	if t.BC.ClientID != "" {
		if t.BC.ClientSecret == "" {
			return "", "", errors.New("this client has its own app registration but no client secret")
		}
		return t.BC.ClientID, t.BC.ClientSecret, nil
	}
	if s.DefaultClientID == "" || s.DefaultClientSecret == "" {
		return "", "", errors.New("no default app registration: set it on the console's Settings page, or give this client its own client id and secret")
	}
	return s.DefaultClientID, s.DefaultClientSecret, nil
}
