package sms

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendMatchesGatewayDocs(t *testing.T) {
	var gotPath, gotKey string
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("X-API-KEY")
		_ = json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()

	// A trailing slash on the base URL must not double up.
	if err := NewClient(srv.URL+"/api/v1/sms/", "k1", "VantageSuite").Send(context.Background(), "+263770000000", "hi"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v1/sms/send/" || gotKey != "k1" {
		t.Fatalf("path %q key %q", gotPath, gotKey)
	}
	if got["to"] != "+263770000000" || got["sender"] != "VantageSuite" || got["message"] != "hi" {
		t.Fatalf("body %v", got)
	}
}

func TestSendErrorCarriesGatewayReply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"Invalid API key"}`))
	}))
	defer srv.Close()

	err := NewClient(srv.URL, "bad", "X").Send(context.Background(), "+263770000000", "hi")
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Invalid API key") {
		t.Fatalf("err = %v", err)
	}
}
