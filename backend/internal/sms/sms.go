package sms

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type Service interface {
	Send(ctx context.Context, mobile, message string) error
}

type client struct {
	baseURL string
	apiKey  string
	sender  string
	http    *http.Client
}

// NewClient talks to the SMS Localhost gateway. baseURL is the API root,
// e.g. https://sms.localhost.co.zw/api/v1/sms; messages go to <baseURL>/send/
// (trailing slash as in the gateway's documentation), with the key in X-API-KEY.
func NewClient(baseURL, apiKey, sender string) Service {
	return &client{baseURL: strings.TrimRight(baseURL, "/"), apiKey: apiKey, sender: sender, http: &http.Client{}}
}

func (c *client) Send(ctx context.Context, mobile, message string) error {
	payload := map[string]string{
		"to":      mobile,
		"sender":  c.sender,
		"message": message,
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/send/", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-KEY", c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		// The gateway's reply says why (bad key, unknown sender ID, no credit, ...).
		reply, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("SMS gateway returned %d: %s", resp.StatusCode, strings.TrimSpace(string(reply)))
	}
	return nil
}
