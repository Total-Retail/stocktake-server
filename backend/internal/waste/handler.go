// Package waste serves waste reporting to the Vantage Suite app (14 Dec 2026).
//
// Staff scan a damaged, broken or expired item, give the quantity and the reason, and send
// it. It waits in Business Central (Vantage Retail waste requests) until somebody with the
// approve right says yes or no, on the app, on the portal's Waste page or in Business
// Central. Stock moves only when an approved request is posted there.
//
// Who: counters.can_report_waste reports, counters.can_approve_waste approves (portal →
// Staff), by phone + OTP or by card on a shared device. Business Central refuses an
// approval by the person who reported it, unless its setup allows that. Only a Vantage
// deployment has it; on LS Central every route answers 501 waste_unsupported.
package waste

import (
	"context"
	"errors"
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
	WasteReasons(ctx context.Context) ([]vantage.WasteReason, error)
	FindWasteItem(ctx context.Context, storeNo, barcode string) (*vantage.WasteItem, error)
	RecordWaste(ctx context.Context, in vantage.WasteIn) (*vantage.WasteResult, error)
	ListWasteRequests(ctx context.Context, f vantage.WasteFilter) ([]vantage.WasteRequest, error)
	GetWasteRequest(ctx context.Context, id string) (*vantage.WasteRequest, error)
	DecideWaste(ctx context.Context, id string, approve bool, approverID, approverName, note string) (*vantage.WasteResult, error)
}

var _ Backend = (*vantage.Client)(nil)

// HeaderDeviceName names the device on a phone sign-in (as for label worksheets).
const HeaderDeviceName = "X-Device-Name"

const (
	maxNote  = 100
	mineDays = 30 // how far back a person sees their own reports on the app
)

type Handler struct {
	db      *gorm.DB
	backend Backend // nil: this deployment has no waste requests (LS Central)
	now     func() time.Time
}

// NewHandler: backend nil when the ERP is not Vantage.
func NewHandler(db *gorm.DB, backend Backend) *Handler {
	return &Handler{db: db, backend: backend, now: time.Now}
}

// SetClock is for tests.
func (h *Handler) SetClock(now func() time.Time) { h.now = now }

// RegisterCounterRoutes goes on the counter route group (counter token, or a shared
// device's token with the tapped-in counter).
func (h *Handler) RegisterCounterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/waste", h.requireBackend)
	g.GET("/stores", h.require(true, true), h.Stores)
	g.GET("/reasons", h.require(true, false), h.Reasons)
	g.GET("/item", h.require(true, false), h.Item)
	g.GET("/requests", h.require(true, false), h.Mine)
	g.POST("/requests", h.require(true, false), h.Record)
	g.GET("/pending", h.require(false, true), h.Pending)
	g.POST("/requests/:request_id/approve", h.require(false, true), h.decideAsCounter(true))
	g.POST("/requests/:request_id/reject", h.require(false, true), h.decideAsCounter(false))
}

// RegisterAdminRoutes goes on the admin group: the portal's Waste page.
func (h *Handler) RegisterAdminRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/waste-requests", h.requireBackend)
	g.GET("", h.List)
	g.POST("/:request_id/approve", h.decideAsAdmin(true))
	g.POST("/:request_id/reject", h.decideAsAdmin(false))
}

func (h *Handler) requireBackend(c *gin.Context) {
	if h.backend == nil {
		c.AbortWithStatusJSON(http.StatusNotImplemented, gin.H{
			"error": "Waste reporting needs a Vantage (Business Central) server; this server uses LS Central.",
			"code":  "waste_unsupported"})
		return
	}
	c.Next()
}

// require lets through a person with any of the rights asked for.
func (h *Handler) require(report, approve bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		canReport, canApprove, err := auth.CounterWasteRights(c.Request.Context(), h.db, c.GetString("user_id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "could not check your permissions"})
			return
		}
		if (report && canReport) || (approve && canApprove) {
			c.Next()
			return
		}
		what := "report waste"
		if !report {
			what = "approve waste"
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": "You are not set up to " + what + "; ask your supervisor.", "code": "waste_not_allowed"})
	}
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

// personName reads a counter's or an admin user's name.
func (h *Handler) personName(c *gin.Context, admin bool) (string, error) {
	sql := `SELECT name FROM counters WHERE id::text = ?`
	if admin {
		sql = `SELECT full_name FROM admin_users WHERE id::text = ?`
	}
	var names []string
	if err := h.db.WithContext(c.Request.Context()).Raw(sql, c.GetString("user_id")).Scan(&names).Error; err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", errNotFound
	}
	return clip(names[0], 100), nil
}

// StoreView is a store waste can be reported at. VantageStoreNo is the BC store.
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
	out := []StoreView{}
	err := h.db.WithContext(c.Request.Context()).Raw(sql+` ORDER BY store_name`, args...).Scan(&out).Error
	return out, err
}

// storeNames maps every BC store number the portal knows to its name.
func (h *Handler) storeNames(ctx context.Context) map[string]string {
	var rows []StoreView
	h.db.WithContext(ctx).Raw(`SELECT id, store_code, store_name, ls_store_code AS vantage_store_no
		FROM stores WHERE ls_store_code <> ''`).Scan(&rows)
	m := map[string]string{}
	for _, s := range rows {
		m[s.VantageStoreNo] = s.StoreName
	}
	return m
}

// at finds the store asked for among the caller's; with none named and exactly one, that one.
// It answers 400 itself when there is none.
func (h *Handler) at(c *gin.Context, storeID string) (*StoreView, bool) {
	list, err := h.stores(c)
	if err != nil {
		h.fail(c, err)
		return nil, false
	}
	if storeID == "" && len(list) == 1 {
		return &list[0], true
	}
	for i := range list {
		if list[i].ID == storeID {
			return &list[i], true
		}
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": "Pick the store the stock is at.", "code": "bad_store"})
	return nil, false
}

func (h *Handler) Stores(c *gin.Context) {
	out, err := h.stores(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ── Report ──────────────────────────────────────────────────────────────────

// Reasons answers GET /waste/reasons.
func (h *Handler) Reasons(c *gin.Context) {
	list, err := h.backend.WasteReasons(c.Request.Context())
	if err != nil {
		h.fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(list))
	for _, r := range list {
		name := r.Description
		if name == "" {
			name = r.Code
		}
		out = append(out, gin.H{"code": r.Code, "description": name, "needs_note": r.NeedsNote})
	}
	c.JSON(http.StatusOK, out)
}

// Item answers GET /waste/item?code=…&store_id=…: what the scan is, before it is reported.
func (h *Handler) Item(c *gin.Context) {
	code := strings.TrimSpace(c.Query("code"))
	if code == "" || len(code) > 50 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "scan or type the item's barcode", "code": "bad_code"})
		return
	}
	store, ok := h.at(c, c.Query("store_id"))
	if !ok {
		return
	}
	it, err := h.backend.FindWasteItem(c.Request.Context(), store.VantageStoreNo, code)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"item_no": it.ItemNo, "variant_code": it.VariantCode, "description": it.Description,
		"unit_of_measure_code": it.UnitOfMeasureCode, "inventory": it.Inventory, "barcode": code})
}

// RequestIn is what the app sends (queued offline, so the same client_id may come more
// than once; Business Central records it once).
type RequestIn struct {
	ClientID   string  `json:"client_id" binding:"required"`
	StoreID    string  `json:"store_id" binding:"required"`
	Barcode    string  `json:"barcode" binding:"required"`
	Quantity   float64 `json:"quantity"`
	ReasonCode string  `json:"reason_code" binding:"required"`
	Note       string  `json:"note"`
	ReportedAt string  `json:"reported_at"`
}

var clientIDRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,50}$`)

func badRequest(c *gin.Context, msg string) {
	c.JSON(http.StatusBadRequest, gin.H{"error": msg, "code": "bad_request"})
}

// Record answers POST /waste/requests.
func (h *Handler) Record(c *gin.Context) {
	var req RequestIn
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	req.Barcode = strings.TrimSpace(req.Barcode)
	switch {
	case !clientIDRe.MatchString(req.ClientID):
		badRequest(c, "client_id must be the request's GUID")
		return
	case req.Barcode == "" || len(req.Barcode) > 50:
		badRequest(c, "scan or type the item's barcode")
		return
	case req.Quantity <= 0:
		badRequest(c, "the quantity must be above 0")
		return
	}
	store, ok := h.at(c, req.StoreID)
	if !ok {
		return
	}
	name, err := h.personName(c, false)
	if err != nil {
		h.fail(c, err)
		return
	}
	reportedAt := strings.TrimSpace(req.ReportedAt)
	if _, err := time.Parse(time.RFC3339Nano, reportedAt); err != nil {
		reportedAt = ""
	}
	res, err := h.backend.RecordWaste(c.Request.Context(), vantage.WasteIn{
		StoreNo: store.VantageStoreNo, ClientID: req.ClientID, Barcode: req.Barcode, Quantity: req.Quantity,
		ReasonCode: strings.TrimSpace(req.ReasonCode), Note: clip(strings.TrimSpace(req.Note), maxNote),
		ReportedByID: c.GetString("user_id"), ReportedBy: name, Device: deviceName(c), ReportedAt: reportedAt,
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, resultView(res))
}

func resultView(r *vantage.WasteResult) gin.H {
	result := r.Result
	if result == "alreadyProcessed" {
		result = "already_processed"
	}
	return gin.H{"result": result, "id": r.ID, "request_no": r.RequestNo, "status": r.Status, "item_no": r.ItemNo,
		"description": r.Description, "posted_document_no": r.PostedDocumentNo}
}

// RequestView is a waste request as the app and the portal show it.
type RequestView struct {
	ID                string  `json:"id"`
	RequestNo         int     `json:"request_no"`
	ClientID          string  `json:"client_id"`
	Status            string  `json:"status"`
	StoreNo           string  `json:"store_no"`
	StoreName         string  `json:"store_name"`
	ItemNo            string  `json:"item_no"`
	VariantCode       string  `json:"variant_code"`
	Description       string  `json:"description"`
	Barcode           string  `json:"barcode"`
	Quantity          float64 `json:"quantity"`
	ReportedQuantity  float64 `json:"reported_quantity"`
	UnitOfMeasureCode string  `json:"unit_of_measure_code"`
	ReasonCode        string  `json:"reason_code"`
	Reason            string  `json:"reason"`
	Note              string  `json:"note"`
	CostAmount        float64 `json:"cost_amount"`
	ReportedBy        string  `json:"reported_by"`
	ReportedByMe      bool    `json:"reported_by_me"`
	DeviceName        string  `json:"device_name"`
	ReportedAt        *string `json:"reported_at"`
	DecidedBy         string  `json:"decided_by"`
	DecidedAt         *string `json:"decided_at"`
	DecisionNote      string  `json:"decision_note"`
	PostedDocumentNo  string  `json:"posted_document_no"`
}

func bcTime(s string) *string {
	if s == "" || strings.HasPrefix(s, "0001-01-01") {
		return nil
	}
	return &s
}

// views builds the list newest first.
func (h *Handler) views(c *gin.Context, list []vantage.WasteRequest) []RequestView {
	names := h.storeNames(c.Request.Context())
	me := c.GetString("user_id")
	sort.SliceStable(list, func(i, j int) bool { return list[i].ReportedAt > list[j].ReportedAt })
	out := make([]RequestView, 0, len(list))
	for _, r := range list {
		store := names[r.StoreNo]
		if store == "" {
			store = r.StoreNo
		}
		out = append(out, RequestView{
			ID: r.ID, RequestNo: r.RequestNo, ClientID: r.ClientID, Status: r.Status, StoreNo: r.StoreNo, StoreName: store,
			ItemNo: r.ItemNo, VariantCode: r.VariantCode, Description: r.Description, Barcode: r.Barcode,
			Quantity: r.Quantity, ReportedQuantity: r.ReportedQuantity, UnitOfMeasureCode: r.UnitOfMeasureCode,
			ReasonCode: r.ReasonCode, Reason: r.ReasonDescription, Note: r.Note, CostAmount: r.CostAmount,
			ReportedBy: r.ReportedBy, ReportedByMe: strings.EqualFold(r.ReportedByID, me), DeviceName: r.Device,
			ReportedAt: bcTime(r.ReportedAt), DecidedBy: r.DecidedBy, DecidedAt: bcTime(r.DecidedAt),
			DecisionNote: r.DecisionNote, PostedDocumentNo: r.PostedDocumentNo,
		})
	}
	return out
}

// Mine answers GET /waste/requests: what the caller reported in the last 30 days, and
// what became of it.
func (h *Handler) Mine(c *gin.Context) {
	list, err := h.backend.ListWasteRequests(c.Request.Context(), vantage.WasteFilter{
		ReportedByID: c.GetString("user_id"), From: h.now().AddDate(0, 0, -mineDays).UTC().Format(time.RFC3339)})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, h.views(c, list))
}

// ── Approve ─────────────────────────────────────────────────────────────────

// Pending answers GET /waste/pending?store_id=…: the requests waiting at the store (every
// store the caller may use when none is named).
func (h *Handler) Pending(c *gin.Context) {
	mine, err := h.stores(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	f := vantage.WasteFilter{Status: "pending"}
	if id := c.Query("store_id"); id != "" {
		store, ok := h.at(c, id)
		if !ok {
			return
		}
		f.StoreNo = store.VantageStoreNo
	} else if len(mine) == 1 {
		f.StoreNo = mine[0].VantageStoreNo
	}
	list, err := h.backend.ListWasteRequests(c.Request.Context(), f)
	if err != nil {
		h.fail(c, err)
		return
	}
	allowed := map[string]bool{}
	for _, s := range mine {
		allowed[s.VantageStoreNo] = true
	}
	shown := list[:0]
	for _, r := range list {
		if allowed[r.StoreNo] {
			shown = append(shown, r)
		}
	}
	c.JSON(http.StatusOK, h.views(c, shown))
}

func (h *Handler) decideAsCounter(approve bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		// A shared device decides only its own store's requests.
		mine, err := h.stores(c)
		if err != nil {
			h.fail(c, err)
			return
		}
		req, err := h.backend.GetWasteRequest(c.Request.Context(), c.Param("request_id"))
		if err != nil {
			h.fail(c, err)
			return
		}
		for _, s := range mine {
			if s.VantageStoreNo == req.StoreNo {
				h.decide(c, approve, false)
				return
			}
		}
		c.JSON(http.StatusForbidden, gin.H{"error": "That request is at another store.", "code": "waste_not_allowed"})
	}
}

func (h *Handler) decideAsAdmin(approve bool) gin.HandlerFunc {
	return func(c *gin.Context) { h.decide(c, approve, true) }
}

func (h *Handler) decide(c *gin.Context, approve, admin bool) {
	var req struct {
		Note string `json:"note"`
	}
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			badRequest(c, err.Error())
			return
		}
	}
	note := clip(strings.TrimSpace(req.Note), maxNote)
	if !approve && note == "" {
		badRequest(c, "say why it is rejected")
		return
	}
	name, err := h.personName(c, admin)
	if err != nil {
		h.fail(c, err)
		return
	}
	res, err := h.backend.DecideWaste(c.Request.Context(), c.Param("request_id"), approve, c.GetString("user_id"), name, note)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, resultView(res))
}

// ── Portal ──────────────────────────────────────────────────────────────────

var harare = func() *time.Location {
	if l, err := time.LoadLocation("Africa/Harare"); err == nil {
		return l
	}
	return time.FixedZone("CAT", 2*3600)
}()

var statuses = map[string]bool{"pending": true, "approved": true, "rejected": true, "posted": true}

// List answers GET /waste-requests?store_id=&status=&from=YYYY-MM-DD&to=YYYY-MM-DD (Harare
// days, to inclusive; default the last 30 days), newest first.
func (h *Handler) List(c *gin.Context) {
	now := h.now().In(harare)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, harare)
	from, to := today.AddDate(0, 0, -29), today
	for _, p := range []struct {
		name string
		into *time.Time
	}{{"from", &from}, {"to", &to}} {
		if s := c.Query(p.name); s != "" {
			t, err := time.ParseInLocation("2006-01-02", s, harare)
			if err != nil {
				badRequest(c, p.name+" must be YYYY-MM-DD")
				return
			}
			*p.into = t
		}
	}
	f := vantage.WasteFilter{Status: c.Query("status"), From: from.UTC().Format(time.RFC3339),
		To: to.AddDate(0, 0, 1).UTC().Format(time.RFC3339)}
	if f.Status != "" && !statuses[f.Status] {
		badRequest(c, "status must be pending, approved, rejected or posted")
		return
	}
	if sid := c.Query("store_id"); sid != "" {
		var nos []string
		if err := h.db.WithContext(c.Request.Context()).Raw(`SELECT ls_store_code FROM stores WHERE id::text = ?`, sid).
			Scan(&nos).Error; err != nil {
			h.fail(c, err)
			return
		}
		if len(nos) == 0 || nos[0] == "" {
			c.JSON(http.StatusOK, []RequestView{})
			return
		}
		f.StoreNo = nos[0]
	}
	list, err := h.backend.ListWasteRequests(c.Request.Context(), f)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, h.views(c, list))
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
