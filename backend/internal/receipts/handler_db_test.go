package receipts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/totalretail/stocktake/internal/auth"
	"github.com/totalretail/stocktake/internal/devices"
	"github.com/totalretail/stocktake/internal/receipts"
	"github.com/totalretail/stocktake/internal/testdb"
	"github.com/totalretail/stocktake/internal/vantage"
	"github.com/totalretail/stocktake/pkg/middleware"
)

type fakeBC struct {
	mu       sync.Mutex
	receipts []vantage.Receipt
	recorded []vantage.ExitCheckIn
	checks   map[string]vantage.ExitCheck
	filters  []vantage.ExitCheckFilter
}

func (f *fakeBC) FindReceipts(_ context.Context, code string) ([]vantage.Receipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []vantage.Receipt{}
	for _, r := range f.receipts {
		if r.ReceiptNo == code || r.ReceiptBarcode == code {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeBC) RecordExitCheck(_ context.Context, in vantage.ExitCheckIn) (*vantage.ExitCheckResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.recorded {
		if r.ClientCheckID == in.ClientCheckID {
			return &vantage.ExitCheckResult{Result: "alreadyProcessed", CheckNo: "EXC1", Outcome: r.Outcome}, nil
		}
	}
	f.recorded = append(f.recorded, in)
	return &vantage.ExitCheckResult{Result: "recorded", ID: "c1", CheckNo: "EXC1", Outcome: in.Outcome, ReceiptFound: in.ReceiptID != ""}, nil
}

func (f *fakeBC) ListExitChecks(_ context.Context, flt vantage.ExitCheckFilter) ([]vantage.ExitCheck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters = append(f.filters, flt)
	out := []vantage.ExitCheck{}
	for _, c := range f.checks {
		out = append(out, c)
	}
	return out, nil
}

func (f *fakeBC) GetExitCheck(_ context.Context, id string) (*vantage.ExitCheck, error) {
	c, ok := f.checks[id]
	if !ok {
		return nil, vantage.ErrLabelNotFound
	}
	return &c, nil
}

type harness struct {
	t      *testing.T
	r      *gin.Engine
	tokens map[string]string
}

func (h *harness) do(method, path, who string, body any, hdr ...string) (int, map[string]any, []any) {
	h.t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.tokens[who])
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.r.ServeHTTP(w, req)
	var obj map[string]any
	var arr []any
	if strings.HasPrefix(strings.TrimSpace(w.Body.String()), "[") {
		json.Unmarshal(w.Body.Bytes(), &arr)
	} else {
		json.Unmarshal(w.Body.Bytes(), &obj)
	}
	return w.Code, obj, arr
}

func codes(ws any) []string {
	var out []string
	for _, w := range ws.([]any) {
		out = append(out, w.(map[string]any)["code"].(string))
	}
	return out
}

func TestReceiptCheckRoutes(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	authSvc := auth.NewService(db, nil, "test-secret-test-secret-test-secret", 10, 3)

	storeID, otherStore := uuid.NewString(), uuid.NewString()
	db.Exec(`INSERT INTO stores (id, store_code, store_name, ls_store_code) VALUES (?, 'S1', 'Spar One', '5002'), (?, 'S2', 'Spar Two', '5003')`, storeID, otherStore)
	guard, err := devices.CreateCounter(ctx, db, "Guard Moyo", "+263771000010", devices.Permissions{CheckReceipts: true})
	if err != nil || !guard.CanCheckReceipts {
		t.Fatalf("create guard: %+v %v", guard, err)
	}
	counter, _ := devices.CreateCounter(ctx, db, "Rudo", "+263771000003", devices.Permissions{})
	if ok, _ := auth.CounterMayLogIn(ctx, db, guard.MobileNumber); !ok {
		t.Error("a receipt checker on no count should be allowed to sign in")
	}

	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	bc := &fakeBC{checks: map[string]vantage.ExitCheck{}, receipts: []vantage.Receipt{
		{ID: "fresh", ReceiptNo: "R100", ReceiptBarcode: "BC-R100", StoreNo: "5002", TransactionType: "Sale",
			TransactionDateTime: "2026-11-29T09:50:00Z", TotalAmount: 12.5, CurrencyCode: "USD",
			Lines: []vantage.ReceiptLine{
				{LineNo: 20000, ItemNo: "2002", Description: "Bread", Barcode: "6002", Quantity: 1},
				{LineNo: 10000, ItemNo: "1001", Description: "Milk", Barcode: "6001", Barcodes: "6001|6001X|6001", Quantity: 3, RefundedQty: 1},
			}},
		{ID: "used", ReceiptNo: "R200", StoreNo: "5003", TransactionType: "Sale", Voided: true,
			TransactionDateTime: "2026-11-29T05:00:00Z", ExitCheckCount: 1, LastExitCheckBy: "Guard Ncube",
			LastExitCheckAt: "2026-11-29T05:10:00Z", LastExitCheckResult: "verified"},
		{ID: "refund", ReceiptNo: "R300", StoreNo: "5002", TransactionType: "Refund", TransactionDateTime: "2026-11-29T09:55:00Z"},
	}}
	gin.SetMode(gin.TestMode)
	build := func(backend receipts.Backend) *gin.Engine {
		r := gin.New()
		counterRoutes := r.Group("",
			middleware.RequireAuth(authSvc, auth.TokenCounter, auth.TokenDevice),
			middleware.ResolveCounter(db),
			middleware.RequireSessionCounter(db))
		adminRoutes := r.Group("", middleware.RequireAuth(authSvc, auth.TokenAdmin))
		h := receipts.NewHandler(db, backend, 120, false)
		h.SetClock(func() time.Time { return now })
		h.RegisterCounterRoutes(counterRoutes)
		h.RegisterAdminRoutes(adminRoutes)
		return r
	}
	tok := func(id string, kind auth.TokenType) string { s, _ := authSvc.IssueToken(id, kind, 1); return s }
	h := &harness{t: t, r: build(bc), tokens: map[string]string{
		"guard": tok(guard.ID, auth.TokenCounter), "counter": tok(counter.ID, auth.TokenCounter),
		"admin": tok(uuid.NewString(), auth.TokenAdmin)}}

	if code, body, _ := h.do("GET", "/receipts/stores", "counter", nil); code != 403 || body["code"] != "receipts_not_allowed" {
		t.Fatalf("counter without permission: %d %v", code, body)
	}
	if code, _, stores := h.do("GET", "/receipts/stores", "guard", nil); code != 200 || len(stores) != 2 {
		t.Fatalf("stores: %d %v", code, stores)
	}

	// A fresh receipt: lines in order, the refund taken off (and said), barcodes de-duplicated.
	code, rc, _ := h.do("GET", "/receipts/lookup?code=BC-R100&store_id="+storeID, "guard", nil)
	if code != 200 || rc["store_name"] != "Spar One" || strings.Join(codes(rc["warnings"]), ",") != "refunded" || rc["age_minutes"] != float64(10) {
		t.Fatalf("lookup R100: %d %v", code, rc)
	}
	lines := rc["lines"].([]any)
	first := lines[0].(map[string]any)
	if first["item_no"] != "1001" || first["quantity"] != float64(2) || len(first["barcodes"].([]any)) != 2 {
		t.Fatalf("first line %v", first)
	}

	// A voided receipt from another store, checked before, five hours old.
	code, rc, _ = h.do("GET", "/receipts/lookup?code=R200&store_id="+storeID, "guard", nil)
	got := codes(rc["warnings"])
	if code != 200 || strings.Join(got, ",") != "voided,already_checked,other_store,old_receipt" {
		t.Fatalf("lookup R200: %d %v", code, got)
	}
	if msg := rc["warnings"].([]any)[1].(map[string]any)["message"].(string); !strings.Contains(msg, "Guard Ncube") || !strings.Contains(msg, "07:10") {
		t.Errorf("already-checked message: %q", msg)
	}
	if _, rc, _ = h.do("GET", "/receipts/lookup?code=R300&store_id="+storeID, "guard", nil); strings.Join(codes(rc["warnings"]), ",") != "not_a_sale" {
		t.Errorf("refund slip: %v", rc["warnings"])
	}
	if code, body, _ := h.do("GET", "/receipts/lookup?code=NOPE&store_id="+storeID, "guard", nil); code != 404 || body["code"] != "receipt_not_found" {
		t.Fatalf("unknown receipt: %d %v", code, body)
	}
	if code, body, _ := h.do("GET", "/receipts/lookup?code=R100", "guard", nil); code != 400 || body["code"] != "bad_store" {
		t.Fatalf("no store with two to choose from: %d %v", code, body)
	}

	// Recording: a discrepancy needs a resolution; the same check twice is recorded once.
	check := map[string]any{
		"client_check_id": "6f9619ff-8b86-d011-b42d-00c04fc964ff", "store_id": storeID, "receipt_id": "fresh", "receipt_ref": "BC-R100",
		"outcome": "discrepancy", "warnings": []string{"old_receipt", "nonsense"},
		"lines":  []any{map[string]any{"receipt_line_no": 10000, "item_no": "1001", "receipt_qty": 2, "seen_qty": 3, "status": "over"}},
		"extras": []any{map[string]any{"barcode": "6009", "quantity": 1}},
	}
	if code, body, _ := h.do("POST", "/receipts/checks", "guard", check); code != 400 || !strings.Contains(body["error"].(string), "resolution") {
		t.Fatalf("no resolution: %d %v", code, body)
	}
	check["resolution"] = "paid_at_till"
	code, res, _ := h.do("POST", "/receipts/checks", "guard", check, receipts.HeaderDeviceName, "TC21-07")
	if code != 200 || res["result"] != "recorded" || res["outcome"] != "discrepancy" {
		t.Fatalf("record: %d %v", code, res)
	}
	in := bc.recorded[0]
	if in.StoreNo != "5002" || in.CheckerID != guard.ID || in.CheckerName != "Guard Moyo" || in.DeviceID != "TC21-07" ||
		in.Resolution != "paidAtTill" || in.Outcome != "discrepancy" || strings.Join(in.Warnings, ",") != "old_receipt" {
		t.Fatalf("sent to BC: %+v", in)
	}
	if code, res, _ := h.do("POST", "/receipts/checks", "guard", check); code != 200 || res["result"] != "already_processed" || len(bc.recorded) != 1 {
		t.Fatalf("again: %d %v", code, res)
	}
	bad := map[string]any{"client_check_id": uuid.NewString(), "store_id": storeID, "receipt_ref": "X", "outcome": "verified",
		"lines": []any{map[string]any{"status": "lost"}}}
	if code, _, _ := h.do("POST", "/receipts/checks", "guard", bad); code != 400 {
		t.Errorf("bad line status: %d", code)
	}
	nf := map[string]any{"client_check_id": uuid.NewString(), "store_id": storeID, "receipt_ref": "R999",
		"outcome": "receipt_not_found", "resolution": "released", "extras": []any{map[string]any{"barcode": "6001", "quantity": 2}}}
	if code, res, _ := h.do("POST", "/receipts/checks", "guard", nf); code != 200 || res["receipt_found"] != false {
		t.Fatalf("not found check: %d %v", code, res)
	}

	// Portal list: Harare days, store filter, snake_case words.
	bc.checks["c1"] = vantage.ExitCheck{ID: "c1", CheckNo: "EXC1", StoreNo: "5002", Outcome: "discrepancy",
		Resolution: "paidAtTill", Warnings: "old_receipt,other_store", CompletedAt: "2026-11-29T09:58:00Z",
		Lines: []vantage.ExitCheckRecordLine{{LineNo: 1, Kind: "extra", Barcode: "6009"}}}
	code, _, list := h.do("GET", "/receipt-checks?store_id="+storeID+"&from=2026-11-29&to=2026-11-29", "admin", nil)
	if code != 200 || len(list) != 1 {
		t.Fatalf("admin list: %d %v", code, list)
	}
	row := list[0].(map[string]any)
	if row["store_name"] != "Spar One" || row["resolution"] != "paid_at_till" || len(row["warnings"].([]any)) != 2 {
		t.Fatalf("row %v", row)
	}
	if f := bc.filters[0]; f.StoreNo != "5002" || f.From != "2026-11-28T22:00:00Z" || f.To != "2026-11-29T22:00:00Z" {
		t.Fatalf("filter %+v", f)
	}
	if code, one, _ := h.do("GET", "/receipt-checks/c1", "admin", nil); code != 200 || len(one["lines"].([]any)) != 1 {
		t.Fatalf("admin get: %d %v", code, one)
	}
	if code, _, _ := h.do("GET", "/receipt-checks", "guard", nil); code != 401 && code != 403 {
		t.Errorf("guard on admin route: %d", code)
	}

	// LS Central: no receipts.
	h.r = build(nil)
	if code, body, _ := h.do("GET", "/receipts/stores", "guard", nil); code != 501 || body["code"] != "receipts_unsupported" {
		t.Errorf("LS: %d %v", code, body)
	}
}

// A shared device: a guard on no count taps in, is on the roster, and only the device's store is used.
func TestReceiptCheckOnSharedDevice(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	authSvc := auth.NewService(db, nil, "test-secret-test-secret-test-secret", 10, 3)
	storeID, otherStore := uuid.NewString(), uuid.NewString()
	db.Exec(`INSERT INTO stores (id, store_code, store_name, ls_store_code) VALUES (?, 'S1', 'Spar One', '5002'), (?, 'S2', 'Spar Two', '5003')`, storeID, otherStore)
	admin := uuid.NewString()
	g, _ := devices.CreateCounter(ctx, db, "Guard Moyo", "+263771000010", devices.Permissions{CheckReceipts: true})
	dev, _ := devices.Enrol(ctx, db, devices.EnrolRequest{Name: "Exit Zebra", InstallID: "install-9", StoreID: &storeID}, admin)
	devices.LinkTag(ctx, db, g.ID, "04A1B2C3D4E5F7", "", admin, false)
	if who, err := devices.Identify(ctx, db, dev, "04A1B2C3D4E5F7"); err != nil || !who.CanCheckReceipts {
		t.Fatalf("guard's tap: %+v %v", who, err)
	}
	if roster, _ := devices.Roster(ctx, db, dev); len(roster) != 1 || !roster[0].CanCheckReceipts {
		t.Fatalf("roster: %+v", roster)
	}

	bc := &fakeBC{checks: map[string]vantage.ExitCheck{}, receipts: []vantage.Receipt{
		{ID: "r", ReceiptNo: "R1", StoreNo: "5002", TransactionType: "Sale"}}}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	counterRoutes := r.Group("",
		middleware.RequireAuth(authSvc, auth.TokenCounter, auth.TokenDevice),
		middleware.ResolveCounter(db),
		middleware.RequireSessionCounter(db))
	receipts.NewHandler(db, bc, 120, false).RegisterCounterRoutes(counterRoutes)
	devTok, _ := authSvc.IssueDeviceToken(dev.ID, dev.TokenVersion, 365)
	h := &harness{t: t, r: r, tokens: map[string]string{"dev": devTok}}

	// The device's one store is used without naming it.
	if code, rc, _ := h.do("GET", "/receipts/lookup?code=R1", "dev", nil, middleware.HeaderCounterID, g.ID); code != 200 || rc["store_name"] != "Spar One" {
		t.Fatalf("device lookup: %d %v", code, rc)
	}
	chk := map[string]any{"client_check_id": uuid.NewString(), "store_id": otherStore, "receipt_id": "r", "outcome": "verified"}
	if code, _, _ := h.do("POST", "/receipts/checks", "dev", chk, middleware.HeaderCounterID, g.ID); code != 400 {
		t.Errorf("other store on a store's device: %d", code)
	}
	chk["store_id"] = storeID
	if code, _, _ := h.do("POST", "/receipts/checks", "dev", chk, middleware.HeaderCounterID, g.ID); code != 200 || bc.recorded[0].DeviceID != "Exit Zebra" {
		t.Fatalf("record on device: %d %+v", code, bc.recorded)
	}
}
