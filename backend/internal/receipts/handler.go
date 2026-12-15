// Package receipts serves Receipt Check to the Vantage Suite app (29 Nov 2026).
//
// Security / loss control stand at the exit with the app. They scan the customer's
// receipt; the app shows what the receipt says was bought (from Business Central), with
// warnings a guard must act on — a receipt already checked, a voided sale, a refund slip,
// another store's receipt, an old receipt. They then confirm the items against what the
// customer has: scan the items or tick the lines, and anything not on the receipt is an
// extra. The check is recorded in Business Central (Vantage Retail recordExitCheck), so
// the same receipt shows as checked at every exit, and loss control report on it in BC
// and on the portal's Receipt Checks page.
//
// Blind check (15 Dec 2026, RECEIPT_BLIND_CHECK, on by default): the lookup says blind,
// and the app then shows the receipt's warnings but not its items, total or item count.
// The guard scans everything the customer has and presses Done; only then does the app
// compare the scans with the receipt (matched, missing, not on the receipt). A blind check
// is recorded with blind_check among its warning codes, so Business Central and the portal
// can tell the two kinds of check apart.
//
// Who: people with counters.can_check_receipts (portal → Staff), by phone + OTP or by
// their card on a shared device. Only a Vantage deployment has receipts; on LS Central
// every route answers 501 receipts_unsupported.
package receipts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/totalretail/stocktake/internal/auth"
	"github.com/totalretail/stocktake/internal/devices"
	"github.com/totalretail/stocktake/internal/vantage"
	"gorm.io/gorm"
)

// Backend is the Business Central side (vantage.Client).
type Backend interface {
	FindReceipts(ctx context.Context, code string) ([]vantage.Receipt, error)
	RecordExitCheck(ctx context.Context, in vantage.ExitCheckIn) (*vantage.ExitCheckResult, error)
	ListExitChecks(ctx context.Context, f vantage.ExitCheckFilter) ([]vantage.ExitCheck, error)
	GetExitCheck(ctx context.Context, id string) (*vantage.ExitCheck, error)
}

var _ Backend = (*vantage.Client)(nil)

// HeaderDeviceName names the device on a phone sign-in (as for label worksheets).
const HeaderDeviceName = "X-Device-Name"

const (
	maxLines  = 500
	maxExtras = 200
	maxNotes  = 250
)

type Handler struct {
	db      *gorm.DB
	backend Backend // nil: this deployment has no receipts (LS Central)
	maxAge  time.Duration
	blind   bool
	now     func() time.Time
}

// NewHandler: backend nil when the ERP is not Vantage. maxAgeMinutes 0: no old-receipt
// warning. blind: the app checks receipts blind (RECEIPT_BLIND_CHECK, see the package comment).
func NewHandler(db *gorm.DB, backend Backend, maxAgeMinutes int, blind bool) *Handler {
	return &Handler{db: db, backend: backend, maxAge: time.Duration(maxAgeMinutes) * time.Minute,
		blind: blind, now: time.Now}
}

// SetClock is for tests.
func (h *Handler) SetClock(now func() time.Time) { h.now = now }

// RegisterCounterRoutes goes on the counter route group (counter token, or a shared
// device's token with the tapped-in counter).
func (h *Handler) RegisterCounterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/receipts", h.requireBackend, h.requireChecker)
	g.GET("/stores", h.Stores)
	g.GET("/lookup", h.Lookup)
	g.POST("/checks", h.Record)
}

// RegisterAdminRoutes goes on the admin group: the portal's Receipt Checks page.
func (h *Handler) RegisterAdminRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/receipt-checks", h.requireBackend)
	g.GET("", h.List)
	g.GET("/:check_id", h.Get)
}

func (h *Handler) requireBackend(c *gin.Context) {
	if h.backend == nil {
		c.AbortWithStatusJSON(http.StatusNotImplemented, gin.H{
			"error": "Receipt checks need a Vantage (Business Central) server; this server uses LS Central.",
			"code":  "receipts_unsupported"})
		return
	}
	c.Next()
}

func (h *Handler) requireChecker(c *gin.Context) {
	ok, err := auth.CounterCanCheckReceipts(c.Request.Context(), h.db, c.GetString("user_id"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "could not check your permissions"})
		return
	}
	if !ok {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": "You are not set up for receipt checks; ask your supervisor.",
			"code":  "receipts_not_allowed"})
		return
	}
	c.Next()
}

// ── Who and where ───────────────────────────────────────────────────────────

func sharedDevice(c *gin.Context) *devices.Device {
	if v, ok := c.Get(devices.CtxDevice); ok {
		if d, ok := v.(*devices.Device); ok {
			return d
		}
	}
	return nil
}

func deviceName(c *gin.Context) string {
	if d := sharedDevice(c); d != nil {
		return clip(d.Name, 100)
	}
	return clip(strings.TrimSpace(c.GetHeader(HeaderDeviceName)), 100)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func (h *Handler) checkerName(c *gin.Context) (string, error) {
	var names []string
	err := h.db.WithContext(c.Request.Context()).Raw(`SELECT name FROM counters WHERE id::text = ?`,
		c.GetString("user_id")).Scan(&names).Error
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", errNotFound
	}
	return names[0], nil
}

// StoreView is a store a check can be made at. VantageStoreNo is the BC store.
type StoreView struct {
	ID             string `json:"id"`
	StoreCode      string `json:"store_code"`
	StoreName      string `json:"store_name"`
	VantageStoreNo string `json:"vantage_store_no"`
}

// stores: the active stores with a BC store number; on a shared device tied to a store, that one.
func (h *Handler) stores(c *gin.Context) ([]StoreView, error) {
	sql := `SELECT id, store_code, store_name, ls_store_code AS vantage_store_no
		FROM stores WHERE active AND ls_store_code <> ''`
	var args []interface{}
	if d := sharedDevice(c); d != nil && d.StoreID != nil {
		sql += ` AND id = ?`
		args = append(args, *d.StoreID)
	}
	sql += ` ORDER BY store_name`
	var out []StoreView
	err := h.db.WithContext(c.Request.Context()).Raw(sql, args...).Scan(&out).Error
	if out == nil {
		out = []StoreView{}
	}
	return out, err
}

// allStoreNames maps every BC store number the portal knows to its name (a receipt may
// be another store's).
func (h *Handler) allStoreNames(ctx context.Context) map[string]string {
	var rows []StoreView
	h.db.WithContext(ctx).Raw(`SELECT id, store_code, store_name, ls_store_code AS vantage_store_no
		FROM stores WHERE ls_store_code <> ''`).Scan(&rows)
	m := map[string]string{}
	for _, s := range rows {
		m[s.VantageStoreNo] = s.StoreName
	}
	return m
}

// pickStore finds storeID among the caller's stores; with "" and exactly one store, that one.
func pickStore(list []StoreView, storeID string) *StoreView {
	if storeID == "" && len(list) == 1 {
		return &list[0]
	}
	for i := range list {
		if list[i].ID == storeID {
			return &list[i]
		}
	}
	return nil
}

func (h *Handler) Stores(c *gin.Context) {
	out, err := h.stores(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ── Lookup ──────────────────────────────────────────────────────────────────

// LineView is a receipt line as the guard checks it. Quantity is what the customer
// should have (sold less refunded).
type LineView struct {
	LineNo            int      `json:"line_no"`
	ItemNo            string   `json:"item_no"`
	VariantCode       string   `json:"variant_code"`
	UnitOfMeasureCode string   `json:"unit_of_measure_code"`
	Description       string   `json:"description"`
	Barcode           string   `json:"barcode"`
	Barcodes          []string `json:"barcodes"`
	Quantity          float64  `json:"quantity"`
	SoldQuantity      float64  `json:"sold_quantity"`
	RefundedQty       float64  `json:"refunded_qty"`
	UnitPrice         float64  `json:"unit_price"`
	LineAmount        float64  `json:"line_amount"`
	Weighed           bool     `json:"weighed"`
}

// Warning is something the guard must see before checking. Severity: stop (do not let
// the customer through on this receipt without a supervisor) | caution.
type Warning struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// ExitCheckSummary is what Business Central knows of earlier checks of the receipt.
type ExitCheckSummary struct {
	Count       int     `json:"count"`
	LastAt      *string `json:"last_at"`
	LastBy      string  `json:"last_by"`
	LastResult  string  `json:"last_result"`
	LastStoreNo string  `json:"last_store_no"`
}

// ReceiptView is a receipt as the app shows it.
type ReceiptView struct {
	ID              string           `json:"id"`
	ReceiptNo       string           `json:"receipt_no"`
	StoreNo         string           `json:"store_no"`
	StoreName       string           `json:"store_name"`
	PosTerminalNo   string           `json:"pos_terminal_no"`
	TransactionNo   string           `json:"transaction_no"`
	TransactionType string           `json:"transaction_type"`
	Voided          bool             `json:"voided"`
	TransactionAt   *string          `json:"transaction_at"`
	AgeMinutes      *int             `json:"age_minutes"`
	CashierName     string           `json:"cashier_name"`
	CustomerName    string           `json:"customer_name"`
	CurrencyCode    string           `json:"currency_code"`
	TotalAmount     float64          `json:"total_amount"`
	NoOfItems       float64          `json:"no_of_items"`
	RefundedAmount  float64          `json:"refunded_amount"`
	ExitChecks      ExitCheckSummary `json:"exit_checks"`
	Warnings        []Warning        `json:"warnings"`
	// Blind: the app hides the lines, total and item count until the guard presses Done.
	// The lines still come with the lookup, so the comparison works if the network drops.
	Blind bool       `json:"blind"`
	Lines []LineView `json:"lines"`
}

func bcTime(s string) *string {
	if s == "" || strings.HasPrefix(s, "0001-01-01") {
		return nil
	}
	return &s
}

func parseTime(s *string) (time.Time, bool) {
	if s == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, *s)
	return t, err == nil
}

var harare = func() *time.Location {
	if l, err := time.LoadLocation("Africa/Harare"); err == nil {
		return l
	}
	return time.FixedZone("CAT", 2*3600)
}()

func splitBarcodes(main, all string) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(b string) {
		b = strings.TrimSpace(b)
		if b != "" && !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	add(main)
	for _, b := range strings.Split(all, "|") {
		add(b)
	}
	return out
}

var resultWords = map[string]string{
	"verified": "verified", "discrepancy": "discrepancy found", "receiptNotFound": "receipt not found",
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

func ageText(m int) string {
	if m < 60 {
		return plural(m, "minute")
	}
	if m < 48*60 {
		return fmt.Sprintf("%d h %02d min", m/60, m%60)
	}
	return plural(m/(24*60), "day")
}

// view builds the receipt the app shows, with its warnings for a check at store `at`.
func (h *Handler) view(r vantage.Receipt, at *StoreView, names map[string]string) ReceiptView {
	v := ReceiptView{
		ID: r.ID, ReceiptNo: r.ReceiptNo, StoreNo: r.StoreNo, StoreName: names[r.StoreNo],
		PosTerminalNo: r.PosTerminalNo, TransactionNo: r.TransactionNo, TransactionType: r.TransactionType,
		Voided: r.Voided, TransactionAt: bcTime(r.TransactionDateTime), CashierName: r.CashierName,
		CustomerName: r.CustomerName, CurrencyCode: r.CurrencyCode, TotalAmount: r.TotalAmount,
		NoOfItems: r.NoOfItems, RefundedAmount: r.RefundedAmount,
		ExitChecks: ExitCheckSummary{Count: r.ExitCheckCount, LastAt: bcTime(r.LastExitCheckAt),
			LastBy: r.LastExitCheckBy, LastResult: r.LastExitCheckResult, LastStoreNo: r.LastExitCheckStore},
		Warnings: []Warning{}, Blind: h.blind, Lines: make([]LineView, 0, len(r.Lines)),
	}
	refunded := r.RefundedAmount > 0
	for _, l := range r.Lines {
		net := l.Quantity - l.RefundedQty
		if net < 0 {
			net = 0
		}
		if l.RefundedQty > 0 {
			refunded = true
		}
		v.Lines = append(v.Lines, LineView{
			LineNo: l.LineNo, ItemNo: l.ItemNo, VariantCode: l.VariantCode, UnitOfMeasureCode: l.UnitOfMeasureCode,
			Description: l.Description, Barcode: l.Barcode, Barcodes: splitBarcodes(l.Barcode, l.Barcodes),
			Quantity: net, SoldQuantity: l.Quantity, RefundedQty: l.RefundedQty, UnitPrice: l.UnitPrice,
			LineAmount: l.LineAmount, Weighed: l.Weighed,
		})
	}
	sort.SliceStable(v.Lines, func(i, j int) bool { return v.Lines[i].LineNo < v.Lines[j].LineNo })

	warn := func(code, sev, msg string) { v.Warnings = append(v.Warnings, Warning{code, sev, msg}) }
	if r.Voided {
		warn("voided", "stop", "This sale was voided at the till: the receipt does not pay for anything.")
	}
	if t := strings.ToLower(r.TransactionType); t != "" && t != "sale" {
		warn("not_a_sale", "stop", fmt.Sprintf("This is a %s slip, not a sales receipt.", strings.ToLower(r.TransactionType)))
	}
	if r.ExitCheckCount > 0 {
		msg := "This receipt has already been checked out"
		if r.LastExitCheckBy != "" {
			msg += " by " + r.LastExitCheckBy
		}
		if t, ok := parseTime(v.ExitChecks.LastAt); ok {
			msg += " at " + t.In(harare).Format("15:04 on 02 Jan")
		}
		if w := resultWords[r.LastExitCheckResult]; w != "" {
			msg += " (" + w + ")"
		}
		if r.ExitCheckCount > 1 {
			msg += fmt.Sprintf(", %d times in all", r.ExitCheckCount)
		}
		warn("already_checked", "stop", msg+". A receipt pays for one trip out.")
	}
	if at != nil && r.StoreNo != "" && r.StoreNo != at.VantageStoreNo {
		name := names[r.StoreNo]
		if name == "" {
			name = "store " + r.StoreNo
		}
		warn("other_store", "caution", "This receipt is from "+name+", not "+at.StoreName+".")
	}
	if t, ok := parseTime(v.TransactionAt); ok {
		m := int(h.now().Sub(t).Minutes())
		if m < 0 {
			m = 0
		}
		v.AgeMinutes = &m
		if h.maxAge > 0 && time.Duration(m)*time.Minute > h.maxAge {
			warn("old_receipt", "caution", "This receipt is "+ageText(m)+" old.")
		}
	}
	if refunded {
		warn("refunded", "caution", "Items on this receipt have been refunded since; only what is still paid for is listed.")
	}
	return v
}

// Lookup answers GET /receipts/lookup?code=…&store_id=…: the receipt whose barcode or
// number is code, as the guard at store_id checks it. 404 receipt_not_found when Business
// Central has no such receipt (the app then lets the guard record a check by hand).
func (h *Handler) Lookup(c *gin.Context) {
	code := strings.TrimSpace(c.Query("code"))
	if code == "" || len(code) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "scan or type the receipt's barcode or number", "code": "bad_code"})
		return
	}
	list, err := h.stores(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	at := pickStore(list, c.Query("store_id"))
	if at == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Pick the store you are checking at.", "code": "bad_store"})
		return
	}
	found, err := h.backend.FindReceipts(c.Request.Context(), code)
	if err != nil {
		h.fail(c, err)
		return
	}
	if len(found) == 0 {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "No receipt " + code + " in Business Central. If the till was offline it may not have arrived yet; you can check the items by hand.",
			"code":  "receipt_not_found"})
		return
	}
	// Two stores with the same number: this store's first, then the newest.
	sort.SliceStable(found, func(i, j int) bool {
		hi, hj := found[i].StoreNo == at.VantageStoreNo, found[j].StoreNo == at.VantageStoreNo
		if hi != hj {
			return hi
		}
		return found[i].TransactionDateTime > found[j].TransactionDateTime
	})
	c.JSON(http.StatusOK, h.view(found[0], at, h.allStoreNames(c.Request.Context())))
}

// ── Record ──────────────────────────────────────────────────────────────────

// LineIn is one receipt line as the guard found it. Status: ok | short | over | not_checked.
type LineIn struct {
	ReceiptLineNo int     `json:"receipt_line_no"`
	ItemNo        string  `json:"item_no"`
	VariantCode   string  `json:"variant_code"`
	Barcode       string  `json:"barcode"`
	ReceiptQty    float64 `json:"receipt_qty"`
	SeenQty       float64 `json:"seen_qty"`
	Status        string  `json:"status"`
}

// ExtraIn is an item the customer had that the receipt does not pay for.
type ExtraIn struct {
	Barcode  string  `json:"barcode"`
	Quantity float64 `json:"quantity"`
}

// CheckIn is what the app sends when the guard finishes a check (queued offline, so the
// same client_check_id may come more than once; Business Central records it once).
type CheckIn struct {
	ClientCheckID string    `json:"client_check_id" binding:"required"`
	StoreID       string    `json:"store_id" binding:"required"`
	ReceiptID     string    `json:"receipt_id"`
	ReceiptRef    string    `json:"receipt_ref"`
	StartedAt     string    `json:"started_at"`
	CompletedAt   string    `json:"completed_at"`
	Outcome       string    `json:"outcome" binding:"required"`
	Resolution    string    `json:"resolution"`
	Notes         string    `json:"notes"`
	Warnings      []string  `json:"warnings"`
	Lines         []LineIn  `json:"lines"`
	Extras        []ExtraIn `json:"extras"`
}

// The app's snake_case words and Business Central's camelCase option names.
var (
	outcomes    = map[string]string{"verified": "verified", "discrepancy": "discrepancy", "receipt_not_found": "receiptNotFound"}
	resolutions = map[string]string{"": "", "paid_at_till": "paidAtTill", "items_left": "itemsLeft",
		"released": "released", "escalated": "escalated", "till_error": "tillError"}
	lineStatuses = map[string]string{"ok": "ok", "short": "short", "over": "over", "not_checked": "notChecked"}
	warningCodes = map[string]bool{"voided": true, "not_a_sale": true, "already_checked": true,
		"other_store": true, "old_receipt": true, "refunded": true, "offline_lookup": true,
		"blind_check": true}
	toSnake = map[string]string{"verified": "verified", "discrepancy": "discrepancy", "receiptNotFound": "receipt_not_found",
		"paidAtTill": "paid_at_till", "itemsLeft": "items_left", "released": "released", "escalated": "escalated",
		"tillError": "till_error", "recorded": "recorded", "alreadyProcessed": "already_processed",
		"notChecked": "not_checked"}
	clientIDRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,50}$`)
)

func snake(s string) string {
	if v, ok := toSnake[s]; ok {
		return v
	}
	return s
}

func badRequest(c *gin.Context, msg string) {
	c.JSON(http.StatusBadRequest, gin.H{"error": msg, "code": "bad_check"})
}

// validTime returns s if it is RFC 3339, else "" (BC then uses now).
func validTime(s string) string {
	s = strings.TrimSpace(s)
	if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
		return ""
	}
	return s
}

// Record answers POST /receipts/checks: records the finished check in Business Central.
func (h *Handler) Record(c *gin.Context) {
	var req CheckIn
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	req.ClientCheckID = strings.TrimSpace(req.ClientCheckID)
	req.ReceiptRef = strings.TrimSpace(req.ReceiptRef)
	req.ReceiptID = strings.TrimSpace(req.ReceiptID)
	outcome, ok := outcomes[req.Outcome]
	switch {
	case !clientIDRe.MatchString(req.ClientCheckID):
		badRequest(c, "client_check_id must be the check's GUID")
		return
	case !ok:
		badRequest(c, "outcome must be verified, discrepancy or receipt_not_found")
		return
	case req.ReceiptID == "" && req.ReceiptRef == "":
		badRequest(c, "say which receipt was checked (receipt_id or receipt_ref)")
		return
	case len(req.Lines) > maxLines || len(req.Extras) > maxExtras:
		badRequest(c, fmt.Sprintf("at most %d lines and %d extra items", maxLines, maxExtras))
		return
	case len([]rune(req.ReceiptRef)) > 100:
		badRequest(c, "receipt_ref is at most 100 characters")
		return
	}
	resolution, ok := resolutions[req.Resolution]
	if !ok {
		badRequest(c, "resolution must be paid_at_till, items_left, released, escalated or till_error")
		return
	}
	if outcome != "verified" && resolution == "" {
		badRequest(c, "say how a check that was not verified ended (resolution)")
		return
	}
	list, err := h.stores(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	at := pickStore(list, req.StoreID)
	if at == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "That store is unknown, inactive, has no Business Central store number, or is not this device's store.",
			"code": "bad_store"})
		return
	}
	name, err := h.checkerName(c)
	if err != nil {
		h.fail(c, err)
		return
	}

	in := vantage.ExitCheckIn{
		ClientCheckID: req.ClientCheckID, ReceiptID: req.ReceiptID, ReceiptRef: clip(req.ReceiptRef, 100),
		StoreNo: at.VantageStoreNo, CheckerID: c.GetString("user_id"), CheckerName: clip(name, 100),
		DeviceID: deviceName(c), StartedAt: validTime(req.StartedAt), CompletedAt: validTime(req.CompletedAt),
		Outcome: outcome, Resolution: resolution, Notes: clip(strings.TrimSpace(req.Notes), maxNotes),
		Warnings: []string{}, Lines: make([]vantage.ExitCheckLine, 0, len(req.Lines)),
		Extras: make([]vantage.ExitCheckExtra, 0, len(req.Extras)),
	}
	for _, w := range req.Warnings {
		if warningCodes[w] {
			in.Warnings = append(in.Warnings, w)
		}
	}
	for _, l := range req.Lines {
		status, ok := lineStatuses[l.Status]
		if !ok {
			badRequest(c, "line status must be ok, short, over or not_checked")
			return
		}
		if l.SeenQty < 0 || l.ReceiptQty < 0 {
			badRequest(c, "quantities cannot be negative")
			return
		}
		in.Lines = append(in.Lines, vantage.ExitCheckLine{
			ReceiptLineNo: l.ReceiptLineNo, ItemNo: clip(l.ItemNo, 20), VariantCode: clip(l.VariantCode, 10),
			Barcode: clip(strings.TrimSpace(l.Barcode), 50), ReceiptQty: l.ReceiptQty, SeenQty: l.SeenQty, Status: status,
		})
	}
	for _, e := range req.Extras {
		b := strings.TrimSpace(e.Barcode)
		if b == "" || e.Quantity <= 0 {
			badRequest(c, "an extra item needs its barcode and a quantity above 0")
			return
		}
		in.Extras = append(in.Extras, vantage.ExitCheckExtra{Barcode: clip(b, 50), Quantity: e.Quantity})
	}

	res, err := h.backend.RecordExitCheck(c.Request.Context(), in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"result": snake(res.Result), "id": res.ID, "check_no": res.CheckNo, "outcome": snake(res.Outcome),
		"receipt_found": res.ReceiptFound, "receipt_no": res.ReceiptNo,
		"loss_value": res.LossValue, "currency_code": res.CurrencyCode,
	})
}

// ── Portal ──────────────────────────────────────────────────────────────────

// CheckView is a recorded check as the portal lists it.
type CheckView struct {
	ID             string          `json:"id"`
	CheckNo        string          `json:"check_no"`
	ReceiptID      string          `json:"receipt_id"`
	ReceiptNo      string          `json:"receipt_no"`
	ReceiptRef     string          `json:"receipt_ref"`
	ReceiptFound   bool            `json:"receipt_found"`
	ReceiptStore   string          `json:"receipt_store_name"`
	ReceiptAt      *string         `json:"receipt_at"`
	StoreNo        string          `json:"store_no"`
	StoreName      string          `json:"store_name"`
	CheckerID      string          `json:"checker_id"`
	CheckerName    string          `json:"checker_name"`
	DeviceName     string          `json:"device_name"`
	StartedAt      *string         `json:"started_at"`
	CompletedAt    *string         `json:"completed_at"`
	Outcome        string          `json:"outcome"`
	Resolution     string          `json:"resolution"`
	Notes          string          `json:"notes"`
	Warnings       []string        `json:"warnings"`
	ReceiptTotal   float64         `json:"receipt_total"`
	ItemsOnReceipt float64         `json:"items_on_receipt"`
	ItemsSeen      float64         `json:"items_seen"`
	ShortQty       float64         `json:"short_qty"`
	OverQty        float64         `json:"over_qty"`
	ExtraQty       float64         `json:"extra_qty"`
	LossValue      float64         `json:"loss_value"`
	CurrencyCode   string          `json:"currency_code"`
	Lines          []CheckLineView `json:"lines,omitempty"`
}

// CheckLineView is one line of a recorded check. Kind: receipt | extra.
type CheckLineView struct {
	LineNo        int     `json:"line_no"`
	Kind          string  `json:"kind"`
	ReceiptLineNo int     `json:"receipt_line_no"`
	ItemNo        string  `json:"item_no"`
	VariantCode   string  `json:"variant_code"`
	Barcode       string  `json:"barcode"`
	Description   string  `json:"description"`
	ReceiptQty    float64 `json:"receipt_qty"`
	SeenQty       float64 `json:"seen_qty"`
	Status        string  `json:"status"`
	UnitPrice     float64 `json:"unit_price"`
	LossValue     float64 `json:"loss_value"`
}

func checkView(e vantage.ExitCheck, names map[string]string, withLines bool) CheckView {
	v := CheckView{
		ID: e.ID, CheckNo: e.CheckNo, ReceiptID: e.ReceiptID, ReceiptNo: e.ReceiptNo, ReceiptRef: e.ReceiptRef,
		ReceiptFound: e.ReceiptFound, ReceiptStore: names[e.ReceiptStoreNo], ReceiptAt: bcTime(e.ReceiptAt),
		StoreNo: e.StoreNo, StoreName: names[e.StoreNo], CheckerID: e.CheckerID, CheckerName: e.CheckerName,
		DeviceName: e.DeviceID, StartedAt: bcTime(e.StartedAt), CompletedAt: bcTime(e.CompletedAt),
		Outcome: snake(e.Outcome), Resolution: snake(e.Resolution), Notes: e.Notes, Warnings: []string{},
		ReceiptTotal: e.ReceiptTotal, ItemsOnReceipt: e.ItemsOnReceipt, ItemsSeen: e.ItemsSeen,
		ShortQty: e.ShortQty, OverQty: e.OverQty, ExtraQty: e.ExtraQty, LossValue: e.LossValue, CurrencyCode: e.CurrencyCode,
	}
	if v.StoreName == "" {
		v.StoreName = e.StoreNo
	}
	for _, w := range strings.Split(e.Warnings, ",") {
		if w = strings.TrimSpace(w); w != "" {
			v.Warnings = append(v.Warnings, w)
		}
	}
	if withLines {
		v.Lines = make([]CheckLineView, 0, len(e.Lines))
		for _, l := range e.Lines {
			v.Lines = append(v.Lines, CheckLineView{
				LineNo: l.LineNo, Kind: l.Kind, ReceiptLineNo: l.ReceiptLineNo, ItemNo: l.ItemNo, VariantCode: l.VariantCode,
				Barcode: l.Barcode, Description: l.Description, ReceiptQty: l.ReceiptQty, SeenQty: l.SeenQty,
				Status: snake(l.Status), UnitPrice: l.UnitPrice, LossValue: l.LossValue,
			})
		}
	}
	return v
}

// day parses YYYY-MM-DD as a Harare day.
func day(s string) (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01-02", s, harare)
	return t, err == nil
}

// List answers GET /receipt-checks?store_id=&from=YYYY-MM-DD&to=YYYY-MM-DD&outcome=&receipt_no=
// (Harare days, to inclusive; default the last 7 days), newest first.
func (h *Handler) List(c *gin.Context) {
	var f vantage.ExitCheckFilter
	now := h.now().In(harare)
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, harare).AddDate(0, 0, -6)
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, harare).AddDate(0, 0, 1)
	if s := c.Query("from"); s != "" {
		t, ok := day(s)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "from must be YYYY-MM-DD"})
			return
		}
		from = t
	}
	if s := c.Query("to"); s != "" {
		t, ok := day(s)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "to must be YYYY-MM-DD"})
			return
		}
		to = t.AddDate(0, 0, 1)
	}
	f.From = from.UTC().Format(time.RFC3339)
	f.To = to.UTC().Format(time.RFC3339)
	if o := c.Query("outcome"); o != "" {
		v, ok := outcomes[o]
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "outcome must be verified, discrepancy or receipt_not_found"})
			return
		}
		f.Outcome = v
	}
	if sid := c.Query("store_id"); sid != "" {
		var nos []string
		if err := h.db.WithContext(c.Request.Context()).Raw(`SELECT ls_store_code FROM stores WHERE id::text = ?`, sid).
			Scan(&nos).Error; err != nil {
			h.fail(c, err)
			return
		}
		if len(nos) == 0 || nos[0] == "" {
			c.JSON(http.StatusOK, []CheckView{})
			return
		}
		f.StoreNo = nos[0]
	}
	f.ReceiptNo = strings.TrimSpace(c.Query("receipt_no"))
	list, err := h.backend.ListExitChecks(c.Request.Context(), f)
	if err != nil {
		h.fail(c, err)
		return
	}
	names := h.allStoreNames(c.Request.Context())
	out := make([]CheckView, 0, len(list))
	for _, e := range list {
		out = append(out, checkView(e, names, false))
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := "", ""
		if out[i].CompletedAt != nil {
			a = *out[i].CompletedAt
		}
		if out[j].CompletedAt != nil {
			b = *out[j].CompletedAt
		}
		return a > b
	})
	c.JSON(http.StatusOK, out)
}

// Get answers GET /receipt-checks/:check_id: one check with its lines.
func (h *Handler) Get(c *gin.Context) {
	e, err := h.backend.GetExitCheck(c.Request.Context(), c.Param("check_id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, checkView(*e, h.allStoreNames(c.Request.Context()), true))
}

// ── Errors ──────────────────────────────────────────────────────────────────

var errNotFound = errors.New("not found")

func (h *Handler) fail(c *gin.Context, err error) {
	var apiErr *vantage.APIError
	switch {
	case errors.Is(err, errNotFound), errors.Is(err, vantage.ErrLabelNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "Not found in Business Central.", "code": "not_found"})
	case errors.As(err, &apiErr):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": apiErr.Message, "code": "vantage_refused"})
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		c.JSON(http.StatusGatewayTimeout, gin.H{"error": "Business Central did not answer in time; try again.", "code": "vantage_unavailable"})
	default:
		c.JSON(http.StatusBadGateway, gin.H{"error": "Could not reach Business Central: " + err.Error(), "code": "vantage_unavailable"})
	}
}
