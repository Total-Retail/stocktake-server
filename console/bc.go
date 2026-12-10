package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// BC talks to Business Central online with an app registration (client credentials),
// as the StockCount server and the Vantage gateway do.
type BC struct {
	LoginBase string // https://login.microsoftonline.com
	APIBase   string // https://api.businesscentral.dynamics.com/v2.0
	HTTP      *http.Client
}

func NewBC() *BC {
	return &BC{LoginBase: "https://login.microsoftonline.com", APIBase: "https://api.businesscentral.dynamics.com/v2.0",
		HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// BCError is a failure a person can act on.
type BCError struct{ Message string }

func (e *BCError) Error() string { return e.Message }

func (b *BC) token(ctx context.Context, tenant, clientID, secret string) (string, error) {
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_secret": {secret},
		"scope": {"https://api.businesscentral.dynamics.com/.default"}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost,
		b.LoginBase+"/"+url.PathEscape(tenant)+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return "", &BCError{"Could not reach Microsoft sign-in: " + err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Desc        string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &out)
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		msg := firstLine(out.Desc)
		switch {
		case strings.Contains(out.Desc, "AADSTS90002"), strings.Contains(out.Desc, "AADSTS900023"):
			return "", &BCError{"There is no Microsoft Entra tenant " + tenant + ". Check the tenant id or domain."}
		case strings.Contains(out.Desc, "AADSTS7000215"), strings.Contains(out.Desc, "AADSTS7000222"):
			return "", &BCError{"The client secret is wrong or has expired."}
		case strings.Contains(out.Desc, "AADSTS700016"):
			return "", &BCError{"The app registration " + clientID + " is not in tenant " + tenant +
				". The client's administrator must consent to it first (admin consent link on the Settings page)."}
		case msg != "":
			return "", &BCError{"Microsoft sign-in refused: " + msg}
		}
		return "", &BCError{fmt.Sprintf("Microsoft sign-in answered %d", resp.StatusCode)}
	}
	return out.AccessToken, nil
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func (b *BC) get(ctx context.Context, token, u string, out any) (int, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return 0, &BCError{"Could not reach Business Central: " + err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusOK && out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode: %w", err)
		}
	}
	return resp.StatusCode, nil
}

type Company struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

// Companies lists the companies in the environment (standard API v2.0).
func (b *BC) Companies(ctx context.Context, tenant, env, clientID, secret string) ([]Company, error) {
	tok, err := b.token(ctx, tenant, clientID, secret)
	if err != nil {
		return nil, err
	}
	var out struct {
		Value []Company `json:"value"`
	}
	u := fmt.Sprintf("%s/%s/%s/api/v2.0/companies", b.APIBase, url.PathEscape(tenant), url.PathEscape(env))
	status, err := b.get(ctx, tok, u, &out)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, &BCError{"There is no Business Central environment " + env + " in tenant " + tenant + " (names are case-sensitive, e.g. Production)."}
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &BCError{"Business Central refused the app registration in " + env +
			". In that environment open Microsoft Entra Applications, add client id " + clientID +
			", set it Enabled and give it the permission sets Vantage Retail - All and D365 BASIC."}
	default:
		return nil, &BCError{fmt.Sprintf("Business Central answered %d listing the companies", status)}
	}
	if out.Value == nil {
		out.Value = []Company{}
	}
	return out.Value, nil
}

type RetailStore struct {
	StoreNo string `json:"storeNo"`
	Name    string `json:"name"`
	Blocked bool   `json:"blocked"`
}

// VantageCheck proves the Vantage Retail API answers in the company (the server's own
// first call is retailStores) and returns its stores.
func (b *BC) VantageCheck(ctx context.Context, tenant, env, companyID, clientID, secret string) ([]RetailStore, error) {
	if !guidRe.MatchString(companyID) {
		return nil, &BCError{"Pick a company first"}
	}
	tok, err := b.token(ctx, tenant, clientID, secret)
	if err != nil {
		return nil, err
	}
	var out struct {
		Value []RetailStore `json:"value"`
	}
	u := fmt.Sprintf("%s/%s/%s/api/totalretailzw/vantage/v1.0/companies(%s)/retailStores",
		b.APIBase, url.PathEscape(tenant), url.PathEscape(env), companyID)
	status, err := b.get(ctx, tok, u, &out)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, &BCError{"The Vantage Retail API is not in this company. Install Vantage Retail in " + env + " first."}
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &BCError{"The app registration may not read Vantage Retail: give it Vantage Retail - All in Microsoft Entra Applications."}
	default:
		return nil, &BCError{fmt.Sprintf("Business Central answered %d for Vantage Retail", status)}
	}
	if out.Value == nil {
		out.Value = []RetailStore{}
	}
	return out.Value, nil
}
