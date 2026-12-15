package vantage

// Waste (14 Dec 2026). Staff scan a damaged, broken or expired item on the app; the report
// waits in Business Central for somebody to approve it, and only then does stock move
// (Vantage Retail docs/WasteRequest_API.md):
//
//   wasteReasons                                      the reason codes staff may choose
//   retailStores(id)/Microsoft.NAV.findWasteItem      what a scan is, with stock on hand
//   retailStores(id)/Microsoft.NAV.recordWaste        records one request (idempotent)
//   wasteRequests                                     the requests, read-only
//   wasteRequests(id)/Microsoft.NAV.approve | reject  the decision

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// WasteReason is a wasteReasons record.
type WasteReason struct {
	Code        string `json:"code"`
	Description string `json:"description"`
	NeedsNote   bool   `json:"needsNote"`
}

// WasteItem is what findWasteItem says a scan is.
type WasteItem struct {
	ItemNo            string  `json:"itemNo"`
	VariantCode       string  `json:"variantCode"`
	Description       string  `json:"description"`
	UnitOfMeasureCode string  `json:"unitOfMeasureCode"`
	Inventory         float64 `json:"inventory"`
}

// WasteIn is what recordWaste takes (as wasteJson).
type WasteIn struct {
	StoreNo      string  `json:"-"`
	ClientID     string  `json:"clientId"`
	Barcode      string  `json:"barcode"`
	Quantity     float64 `json:"quantity"`
	ReasonCode   string  `json:"reasonCode"`
	Note         string  `json:"note"`
	ReportedByID string  `json:"reportedById"`
	ReportedBy   string  `json:"reportedBy"`
	Device       string  `json:"device"`
	ReportedAt   string  `json:"reportedAt,omitempty"`
}

// WasteResult is what recordWaste, approve and reject return. Result: recorded |
// alreadyProcessed | approved | rejected; Status: pending | approved | rejected | posted.
type WasteResult struct {
	Result           string `json:"result"`
	ID               string `json:"id"`
	RequestNo        int    `json:"requestNo"`
	Status           string `json:"status"`
	ItemNo           string `json:"itemNo"`
	Description      string `json:"description"`
	PostedDocumentNo string `json:"postedDocumentNo"`
}

// WasteRequest is a wasteRequests record.
type WasteRequest struct {
	ID                string  `json:"id"`
	RequestNo         int     `json:"requestNo"`
	ClientID          string  `json:"clientId"`
	Status            string  `json:"status"`
	StoreNo           string  `json:"storeNo"`
	ItemNo            string  `json:"itemNo"`
	VariantCode       string  `json:"variantCode"`
	Description       string  `json:"description"`
	Barcode           string  `json:"barcode"`
	Quantity          float64 `json:"quantity"`
	ReportedQuantity  float64 `json:"reportedQuantity"`
	UnitOfMeasureCode string  `json:"unitOfMeasureCode"`
	ReasonCode        string  `json:"reasonCode"`
	ReasonDescription string  `json:"reasonDescription"`
	Note              string  `json:"note"`
	CostAmount        float64 `json:"costAmount"`
	ReportedByID      string  `json:"reportedById"`
	ReportedBy        string  `json:"reportedBy"`
	Device            string  `json:"device"`
	ReportedAt        string  `json:"reportedAt"`
	DecidedByID       string  `json:"decidedById"`
	DecidedBy         string  `json:"decidedBy"`
	DecidedAt         string  `json:"decidedAt"`
	DecisionNote      string  `json:"decisionNote"`
	PostedDocumentNo  string  `json:"postedDocumentNo"`
}

// WasteFilter narrows ListWasteRequests; empty fields do not filter. From/To are ISO 8601
// date-times on reportedAt (To exclusive).
type WasteFilter struct {
	StoreNo      string
	Status       string
	ReportedByID string
	From         string
	To           string
}

// WasteReasons lists the reasons staff may choose.
func (c *Client) WasteReasons(ctx context.Context) ([]WasteReason, error) {
	var out []WasteReason
	if err := c.getList(ctx, "wasteReasons", "", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// FindWasteItem says what barcode is at the store, or refuses with Business Central's sentence.
func (c *Client) FindWasteItem(ctx context.Context, storeNo, barcode string) (*WasteItem, error) {
	storeID, err := c.retailStoreID(ctx, storeNo)
	if err != nil {
		return nil, err
	}
	var out WasteItem
	if err := c.callAction(ctx, "retailStores", storeID, "findWasteItem", map[string]any{"barcode": barcode}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RecordWaste records one request. The same clientId sent again records nothing new and
// answers alreadyProcessed.
func (c *Client) RecordWaste(ctx context.Context, in WasteIn) (*WasteResult, error) {
	storeID, err := c.retailStoreID(ctx, in.StoreNo)
	if err != nil {
		return nil, err
	}
	js, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var out WasteResult
	if err := c.callAction(ctx, "retailStores", storeID, "recordWaste", map[string]any{"wasteJson": string(js)}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListWasteRequests returns the requests matching the filter.
func (c *Client) ListWasteRequests(ctx context.Context, f WasteFilter) ([]WasteRequest, error) {
	var parts []string
	if f.Status != "" {
		parts = append(parts, "status eq "+odataString(f.Status))
	}
	if f.StoreNo != "" {
		parts = append(parts, "storeNo eq "+odataString(f.StoreNo))
	}
	if f.ReportedByID != "" {
		parts = append(parts, "reportedById eq "+odataString(f.ReportedByID))
	}
	if f.From != "" {
		parts = append(parts, "reportedAt ge "+f.From)
	}
	if f.To != "" {
		parts = append(parts, "reportedAt lt "+f.To)
	}
	var out []WasteRequest
	if err := c.getList(ctx, "wasteRequests", strings.Join(parts, " and "), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetWasteRequest reads one request.
func (c *Client) GetWasteRequest(ctx context.Context, id string) (*WasteRequest, error) {
	if err := checkGUID(id); err != nil {
		return nil, err
	}
	status, body, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s/wasteRequests(%s)", c.apiBase, url.PathEscape(id)), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("get waste request: %w", err)
	}
	if status != http.StatusOK {
		return nil, labelError(status, body)
	}
	var out WasteRequest
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode waste request: %w", err)
	}
	return &out, nil
}

// DecideWaste approves or rejects a request.
func (c *Client) DecideWaste(ctx context.Context, id string, approve bool, approverID, approverName, note string) (*WasteResult, error) {
	if err := checkGUID(id); err != nil {
		return nil, err
	}
	action := "reject"
	if approve {
		action = "approve"
	}
	var out WasteResult
	if err := c.callAction(ctx, "wasteRequests", id, action,
		map[string]any{"approverId": approverID, "approverName": approverName, "note": note}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
