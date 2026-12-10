package vantage

// Receipt checks at the exit (29 Nov 2026). Security / loss control scan a customer's
// receipt on the way out of the store, see what the receipt says was bought, and confirm
// it against what the customer has. This file is the server's side of the Vantage Retail
// receipt-check API (Vantage_Suite_Receipt_Check.md §BC, built by the extension):
//
//   receipts               posted POS sales, read-only, with receiptLines
//   retailStores(id)/Microsoft.NAV.recordExitCheck   records one check (idempotent)
//   receiptExitChecks      the checks recorded, read-only, with receiptExitCheckLines
//
// Business Central keeps the checks, so a receipt checked at one exit shows as checked
// at every other, and loss control can report on them in Business Central too.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Receipt is a receipts record: one posted POS transaction as printed on the slip.
type Receipt struct {
	ID                  string        `json:"id"`
	ReceiptNo           string        `json:"receiptNo"`
	ReceiptBarcode      string        `json:"receiptBarcode"`
	StoreNo             string        `json:"storeNo"`
	PosTerminalNo       string        `json:"posTerminalNo"`
	TransactionNo       string        `json:"transactionNo"`
	TransactionType     string        `json:"transactionType"` // Sale | Refund | ...
	Voided              bool          `json:"voided"`
	TransactionDateTime string        `json:"transactionDateTime"`
	CashierID           string        `json:"cashierId"`
	CashierName         string        `json:"cashierName"`
	CustomerNo          string        `json:"customerNo"`
	CustomerName        string        `json:"customerName"`
	CurrencyCode        string        `json:"currencyCode"`
	TotalAmount         float64       `json:"totalAmount"`
	NoOfItems           float64       `json:"noOfItems"`
	RefundedAmount      float64       `json:"refundedAmount"`
	ExitCheckCount      int           `json:"exitCheckCount"`
	LastExitCheckAt     string        `json:"lastExitCheckAt"`
	LastExitCheckBy     string        `json:"lastExitCheckBy"`
	LastExitCheckResult string        `json:"lastExitCheckResult"`
	LastExitCheckStore  string        `json:"lastExitCheckStoreNo"`
	Lines               []ReceiptLine `json:"receiptLines,omitempty"`
}

// ReceiptLine is a receiptLines record (voided till lines are not returned).
type ReceiptLine struct {
	ID                string `json:"id"`
	LineNo            int    `json:"lineNo"`
	ItemNo            string `json:"itemNo"`
	VariantCode       string `json:"variantCode"`
	UnitOfMeasureCode string `json:"unitOfMeasureCode"`
	Description       string `json:"description"`
	Barcode           string `json:"barcode"`
	// Barcodes: every barcode of the item + variant + unit, "|"-separated (the till's first).
	Barcodes       string  `json:"barcodes"`
	Quantity       float64 `json:"quantity"`
	RefundedQty    float64 `json:"refundedQty"`
	UnitPrice      float64 `json:"unitPrice"`
	DiscountAmount float64 `json:"discountAmount"`
	LineAmount     float64 `json:"lineAmount"`
	// Weighed: sold by weight (scale / price-embedded barcode): the guard ticks it, not counts it.
	Weighed bool `json:"weighed"`
}

// ExitCheckLine is one receipt line as the guard found it (recordExitCheck input).
// Status: ok | short | over | notChecked.
type ExitCheckLine struct {
	ReceiptLineNo int     `json:"receiptLineNo"`
	ItemNo        string  `json:"itemNo"`
	VariantCode   string  `json:"variantCode"`
	Barcode       string  `json:"barcode"`
	ReceiptQty    float64 `json:"receiptQty"`
	SeenQty       float64 `json:"seenQty"`
	Status        string  `json:"status"`
}

// ExitCheckExtra is an item the customer had that is not on the receipt (a barcode the
// guard scanned that matched no line, or more of it than the receipt allows).
type ExitCheckExtra struct {
	Barcode  string  `json:"barcode"`
	Quantity float64 `json:"quantity"`
}

// ExitCheckIn is what recordExitCheck takes (as checkJson). ReceiptID is "" when the
// receipt was not found (or there was no connection when it was scanned): Business
// Central then looks receiptRef up itself and keeps the check either way.
type ExitCheckIn struct {
	ClientCheckID string           `json:"clientCheckId"`
	ReceiptID     string           `json:"receiptId"`
	ReceiptRef    string           `json:"receiptRef"`
	StoreNo       string           `json:"storeNo"`
	CheckerID     string           `json:"checkerId"`
	CheckerName   string           `json:"checkerName"`
	DeviceID      string           `json:"deviceId"`
	StartedAt     string           `json:"startedAt,omitempty"`
	CompletedAt   string           `json:"completedAt,omitempty"`
	Outcome       string           `json:"outcome"`    // verified | discrepancy | receiptNotFound
	Resolution    string           `json:"resolution"` // "" | paidAtTill | itemsLeft | released | escalated | tillError
	Notes         string           `json:"notes"`
	Warnings      []string         `json:"warnings"`
	Lines         []ExitCheckLine  `json:"lines"`
	Extras        []ExitCheckExtra `json:"extras"`
}

// ExitCheckResult is what recordExitCheck returns. Result: recorded | alreadyProcessed.
type ExitCheckResult struct {
	Result       string  `json:"result"`
	ID           string  `json:"id"`
	CheckNo      string  `json:"checkNo"`
	Outcome      string  `json:"outcome"`
	ReceiptFound bool    `json:"receiptFound"`
	ReceiptNo    string  `json:"receiptNo"`
	LossValue    float64 `json:"lossValue"`
	CurrencyCode string  `json:"currencyCode"`
}

// ExitCheck is a receiptExitChecks record.
type ExitCheck struct {
	ID             string                `json:"id"`
	CheckNo        string                `json:"checkNo"`
	ClientCheckID  string                `json:"clientCheckId"`
	ReceiptID      string                `json:"receiptId"`
	ReceiptNo      string                `json:"receiptNo"`
	ReceiptRef     string                `json:"receiptRef"`
	ReceiptFound   bool                  `json:"receiptFound"`
	ReceiptStoreNo string                `json:"receiptStoreNo"`
	ReceiptAt      string                `json:"receiptDateTime"`
	StoreNo        string                `json:"storeNo"`
	CheckerID      string                `json:"checkerId"`
	CheckerName    string                `json:"checkerName"`
	DeviceID       string                `json:"deviceId"`
	StartedAt      string                `json:"startedAt"`
	CompletedAt    string                `json:"completedAt"`
	Outcome        string                `json:"outcome"`
	Resolution     string                `json:"resolution"`
	Notes          string                `json:"notes"`
	Warnings       string                `json:"warnings"` // comma-separated codes
	ReceiptTotal   float64               `json:"receiptTotal"`
	ItemsOnReceipt float64               `json:"itemsOnReceipt"`
	ItemsSeen      float64               `json:"itemsSeen"`
	ShortQty       float64               `json:"shortQty"`
	OverQty        float64               `json:"overQty"`
	ExtraQty       float64               `json:"extraQty"`
	LossValue      float64               `json:"lossValue"`
	CurrencyCode   string                `json:"currencyCode"`
	Lines          []ExitCheckRecordLine `json:"receiptExitCheckLines,omitempty"`
}

// ExitCheckRecordLine is a receiptExitCheckLines record. Kind: receipt | extra;
// Status: ok | short | over | notChecked (receipt lines), extra (extra lines).
type ExitCheckRecordLine struct {
	ID            string  `json:"id"`
	LineNo        int     `json:"lineNo"`
	Kind          string  `json:"kind"`
	ReceiptLineNo int     `json:"receiptLineNo"`
	ItemNo        string  `json:"itemNo"`
	VariantCode   string  `json:"variantCode"`
	Barcode       string  `json:"barcode"`
	Description   string  `json:"description"`
	ReceiptQty    float64 `json:"receiptQty"`
	SeenQty       float64 `json:"seenQty"`
	Status        string  `json:"status"`
	UnitPrice     float64 `json:"unitPrice"`
	LossValue     float64 `json:"lossValue"`
}

// ExitCheckFilter narrows ListExitChecks; empty fields do not filter. From/To are
// ISO 8601 date-times on completedAt (To exclusive).
type ExitCheckFilter struct {
	StoreNo   string
	CheckerID string
	Outcome   string
	ReceiptNo string
	From      string
	To        string
}

// FindReceipts returns the receipts (with lines) whose receiptBarcode or receiptNo is
// code: normally one; more only if two stores print the same number.
func (c *Client) FindReceipts(ctx context.Context, code string) ([]Receipt, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return []Receipt{}, nil
	}
	filter := fmt.Sprintf("receiptBarcode eq %s or receiptNo eq %s", odataString(code), odataString(code))
	endpoint := c.apiBase + "/receipts?$filter=" + queryEscape(filter) + "&$expand=receiptLines&$top=5"
	status, body, err := c.do(ctx, http.MethodGet, endpoint, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("find receipt: %w", err)
	}
	if status != http.StatusOK {
		return nil, labelError(status, body)
	}
	var pg struct {
		Value []Receipt `json:"value"`
	}
	if err := json.Unmarshal(body, &pg); err != nil {
		return nil, fmt.Errorf("decode receipts: %w", err)
	}
	for i := range pg.Value {
		if pg.Value[i].Lines == nil {
			pg.Value[i].Lines = []ReceiptLine{}
		}
	}
	if pg.Value == nil {
		pg.Value = []Receipt{}
	}
	return pg.Value, nil
}

// retailStoreID returns the retailStores id of the store number.
func (c *Client) retailStoreID(ctx context.Context, storeNo string) (string, error) {
	c.storeIDMu.Lock()
	id, ok := c.storeIDs[storeNo]
	c.storeIDMu.Unlock()
	if ok {
		return id, nil
	}
	var stores []retailStore
	if err := c.getList(ctx, "retailStores", "storeNo eq "+odataString(storeNo), &stores); err != nil {
		return "", err
	}
	if len(stores) == 0 {
		return "", &APIError{Status: http.StatusBadRequest,
			Message: fmt.Sprintf("Store %s is not a retail store in Business Central.", storeNo)}
	}
	c.storeIDMu.Lock()
	if c.storeIDs == nil {
		c.storeIDs = map[string]string{}
	}
	c.storeIDs[storeNo] = stores[0].ID
	c.storeIDMu.Unlock()
	return stores[0].ID, nil
}

// RecordExitCheck records one check at the store (bound action recordExitCheck on
// retailStores). The same clientCheckId sent again records nothing new and answers
// alreadyProcessed with the check recorded the first time.
func (c *Client) RecordExitCheck(ctx context.Context, in ExitCheckIn) (*ExitCheckResult, error) {
	storeID, err := c.retailStoreID(ctx, in.StoreNo)
	if err != nil {
		return nil, err
	}
	if in.Lines == nil {
		in.Lines = []ExitCheckLine{}
	}
	if in.Extras == nil {
		in.Extras = []ExitCheckExtra{}
	}
	if in.Warnings == nil {
		in.Warnings = []string{}
	}
	js, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var out ExitCheckResult
	if err := c.callAction(ctx, "retailStores", storeID, "recordExitCheck",
		map[string]any{"checkJson": string(js)}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListExitChecks returns the recorded checks matching the filter (without lines).
func (c *Client) ListExitChecks(ctx context.Context, f ExitCheckFilter) ([]ExitCheck, error) {
	var parts []string
	if f.StoreNo != "" {
		parts = append(parts, "storeNo eq "+odataString(f.StoreNo))
	}
	if f.CheckerID != "" {
		parts = append(parts, "checkerId eq "+odataString(f.CheckerID))
	}
	if f.Outcome != "" {
		parts = append(parts, "outcome eq "+odataString(f.Outcome))
	}
	if f.ReceiptNo != "" {
		parts = append(parts, "receiptNo eq "+odataString(f.ReceiptNo))
	}
	// Date-time literals are bare in OData v4; the values were parsed by the caller.
	if f.From != "" {
		parts = append(parts, "completedAt ge "+f.From)
	}
	if f.To != "" {
		parts = append(parts, "completedAt lt "+f.To)
	}
	var out []ExitCheck
	if err := c.getList(ctx, "receiptExitChecks", strings.Join(parts, " and "), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []ExitCheck{}
	}
	return out, nil
}

// GetExitCheck reads one recorded check with its lines.
func (c *Client) GetExitCheck(ctx context.Context, id string) (*ExitCheck, error) {
	if err := checkGUID(id); err != nil {
		return nil, err
	}
	status, body, err := c.do(ctx, http.MethodGet,
		fmt.Sprintf("%s/receiptExitChecks(%s)?$expand=receiptExitCheckLines", c.apiBase, id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("get exit check: %w", err)
	}
	if status != http.StatusOK {
		return nil, labelError(status, body)
	}
	var ec ExitCheck
	if err := json.Unmarshal(body, &ec); err != nil {
		return nil, fmt.Errorf("decode exit check: %w", err)
	}
	if ec.Lines == nil {
		ec.Lines = []ExitCheckRecordLine{}
	}
	return &ec, nil
}
