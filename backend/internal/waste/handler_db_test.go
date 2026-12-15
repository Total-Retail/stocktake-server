package waste_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/totalretail/stocktake/internal/auth"
	"github.com/totalretail/stocktake/internal/devices"
	"github.com/totalretail/stocktake/internal/testdb"
	"github.com/totalretail/stocktake/internal/vantage"
	"github.com/totalretail/stocktake/internal/waste"
	"github.com/totalretail/stocktake/pkg/middleware"
)

// fakeBC keeps waste requests the way Business Central does.
type fakeBC struct {
	recorded []vantage.WasteIn
	requests []vantage.WasteRequest
	filters  []vantage.WasteFilter
	decided  []string
}

func (f *fakeBC) WasteReasons(context.Context) ([]vantage.WasteReason, error) {
	return []vantage.WasteReason{{Code: "BROKEN", Description: "Broken"}, {Code: "OTHER", NeedsNote: true}}, nil
}

func (f *fakeBC) FindWasteItem(_ context.Context, storeNo, barcode string) (*vantage.WasteItem, error) {
	if barcode != "6001" {
		return nil, &vantage.APIError{Status: 400, Message: "No item has the barcode or number " + barcode + "."}
	}
	return &vantage.WasteItem{ItemNo: "1001", Description: "Milk at " + storeNo, UnitOfMeasureCode: "EACH", Inventory: 12}, nil
}

func (f *fakeBC) RecordWaste(_ context.Context, in vantage.WasteIn) (*vantage.WasteResult, error) {
	for _, r := range f.recorded {
		if r.ClientID == in.ClientID {
			return &vantage.WasteResult{Result: "alreadyProcessed", RequestNo: 1, Status: "pending"}, nil
		}
	}
	f.recorded = append(f.recorded, in)
	return &vantage.WasteResult{Result: "recorded", RequestNo: 1, Status: "pending"}, nil
}

func (f *fakeBC) ListWasteRequests(_ context.Context, flt vantage.WasteFilter) ([]vantage.WasteRequest, error) {
	f.filters = append(f.filters, flt)
	out := []vantage.WasteRequest{}
	for _, r := range f.requests {
		if (flt.StoreNo == "" || r.StoreNo == flt.StoreNo) && (flt.Status == "" || r.Status == flt.Status) &&
			(flt.ReportedByID == "" || r.ReportedByID == flt.ReportedByID) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeBC) GetWasteRequest(_ context.Context, id string) (*vantage.WasteRequest, error) {
	for _, r := range f.requests {
		if r.ID == id {
			return &r, nil
		}
	}
	return nil, vantage.ErrLabelNotFound
}

func (f *fakeBC) DecideWaste(_ context.Context, id string, approve bool, _, name, note string) (*vantage.WasteResult, error) {
	word := "rejected"
	if approve {
		word = "approved"
	}
	f.decided = append(f.decided, id+" "+word+" by "+name+" "+note)
	return &vantage.WasteResult{Result: word, ID: id, Status: word}, nil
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

func TestWasteRoutes(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	authSvc := auth.NewService(db, nil, "test-secret-test-secret-test-secret", 10, 3)
	storeID, otherStore := uuid.NewString(), uuid.NewString()
	db.Exec(`INSERT INTO stores (id, store_code, store_name, ls_store_code) VALUES (?, 'S1', 'Msasa', '101'), (?, 'S2', 'Borrowdale', '102')`, storeID, otherStore)

	staff, err := devices.CreateCounter(ctx, db, "Tendai Moyo", "+263771000020", devices.Permissions{ReportWaste: true})
	if err != nil || !staff.CanReportWaste || staff.CanApproveWaste {
		t.Fatalf("create staff: %+v %v", staff, err)
	}
	boss, _ := devices.CreateCounter(ctx, db, "Rudo Ncube", "+263771000021", devices.Permissions{ApproveWaste: true})
	nobody, _ := devices.CreateCounter(ctx, db, "Farai", "+263771000022", devices.Permissions{})
	for _, p := range []*devices.CounterWithTag{staff, boss} {
		if ok, _ := auth.CounterMayLogIn(ctx, db, p.MobileNumber); !ok {
			t.Errorf("%s should be allowed to sign in", p.Name)
		}
	}
	adminID := uuid.NewString()
	if err := db.Exec(`INSERT INTO admin_users (id, username, password_hash, full_name) VALUES (?, 'boss', 'x', 'Head Office')`, adminID).Error; err != nil {
		t.Fatalf("admin: %v", err)
	}

	bc := &fakeBC{}
	gin.SetMode(gin.TestMode)
	build := func(backend waste.Backend) *gin.Engine {
		r := gin.New()
		counterRoutes := r.Group("", middleware.RequireAuth(authSvc, auth.TokenCounter, auth.TokenDevice),
			middleware.ResolveCounter(db), middleware.RequireSessionCounter(db))
		adminRoutes := r.Group("", middleware.RequireAuth(authSvc, auth.TokenAdmin))
		h := waste.NewHandler(db, backend)
		h.SetClock(func() time.Time { return time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC) })
		h.RegisterCounterRoutes(counterRoutes)
		h.RegisterAdminRoutes(adminRoutes)
		return r
	}
	tok := func(id string, kind auth.TokenType) string { s, _ := authSvc.IssueToken(id, kind, 1); return s }
	h := &harness{t: t, r: build(bc), tokens: map[string]string{
		"staff": tok(staff.ID, auth.TokenCounter), "boss": tok(boss.ID, auth.TokenCounter),
		"nobody": tok(nobody.ID, auth.TokenCounter), "admin": tok(adminID, auth.TokenAdmin)}}

	// Rights: each route only for its own tick.
	for _, c := range []struct{ method, path, who string }{
		{"GET", "/waste/stores", "nobody"}, {"GET", "/waste/pending", "staff"}, {"GET", "/waste/reasons", "boss"},
		{"POST", "/waste/requests/x/approve", "staff"},
	} {
		if code, body, _ := h.do(c.method, c.path, c.who, nil); code != 403 || body["code"] != "waste_not_allowed" {
			t.Errorf("%s %s as %s: %d %v", c.method, c.path, c.who, code, body)
		}
	}
	if code, _, list := h.do("GET", "/waste/reasons", "staff", nil); code != 200 || list[1].(map[string]any)["description"] != "OTHER" || list[1].(map[string]any)["needs_note"] != true {
		t.Fatalf("reasons: %d %v", code, list)
	}
	if code, it, _ := h.do("GET", "/waste/item?code=6001&store_id="+storeID, "staff", nil); code != 200 || it["description"] != "Milk at 101" || it["inventory"] != float64(12) {
		t.Fatalf("item: %d %v", code, it)
	}
	if code, it, _ := h.do("GET", "/waste/item?code=999&store_id="+storeID, "staff", nil); code != 422 || it["error"] != "No item has the barcode or number 999." {
		t.Fatalf("unknown item: %d %v", code, it)
	}

	// Report: who and where come from the server, not the app; twice is once.
	req := map[string]any{"client_id": "6f9619ff-8b86-d011-b42d-00c04fc964ff", "store_id": storeID, "barcode": " 6001 ",
		"quantity": 2, "reason_code": "BROKEN", "note": strings.Repeat("x", 120), "reported_at": "2026-12-14T09:00:00Z"}
	if code, res, _ := h.do("POST", "/waste/requests", "staff", req, waste.HeaderDeviceName, "TC21-07"); code != 200 || res["result"] != "recorded" || res["status"] != "pending" {
		t.Fatalf("record: %d %v", code, res)
	}
	if in := bc.recorded[0]; in.StoreNo != "101" || in.ReportedBy != "Tendai Moyo" || in.ReportedByID != staff.ID ||
		in.Device != "TC21-07" || in.Barcode != "6001" || in.Quantity != 2 || len(in.Note) != 100 || in.ReportedAt != "2026-12-14T09:00:00Z" {
		t.Fatalf("sent to BC: %+v", in)
	}
	if code, res, _ := h.do("POST", "/waste/requests", "staff", req); code != 200 || res["result"] != "already_processed" || len(bc.recorded) != 1 {
		t.Fatalf("again: %d %v", code, res)
	}
	req["quantity"] = 0
	if code, _, _ := h.do("POST", "/waste/requests", "staff", req); code != 400 {
		t.Errorf("quantity 0: %d", code)
	}

	// Lists: my own with what became of them; the approver's pending ones.
	a, b := uuid.NewString(), uuid.NewString()
	bc.requests = []vantage.WasteRequest{
		{ID: a, RequestNo: 1, StoreNo: "101", Status: "pending", ReportedByID: staff.ID, ReportedAt: "2026-12-14T08:00:00Z"},
		{ID: b, RequestNo: 2, StoreNo: "102", Status: "rejected", DecisionNote: "Still sellable", ReportedByID: staff.ID,
			ReportedAt: "2026-12-14T09:00:00Z", DecidedAt: "0001-01-01T00:00:00Z"},
		{ID: uuid.NewString(), StoreNo: "999", Status: "pending", ReportedByID: "x"},
	}
	code, _, mine := h.do("GET", "/waste/requests", "staff", nil)
	if code != 200 || len(mine) != 2 || mine[0].(map[string]any)["request_no"] != float64(2) || mine[0].(map[string]any)["decided_at"] != nil ||
		mine[0].(map[string]any)["store_name"] != "Borrowdale" || mine[0].(map[string]any)["reported_by_me"] != true {
		t.Fatalf("mine: %d %v", code, mine)
	}
	if f := bc.filters[0]; f.ReportedByID != staff.ID || f.From != "2026-11-14T10:00:00Z" {
		t.Fatalf("filter %+v", f)
	}
	if code, _, list := h.do("GET", "/waste/pending", "boss", nil); code != 200 || len(list) != 1 || list[0].(map[string]any)["id"] != a {
		t.Fatalf("pending, without the store the portal does not know: %d %v", code, list)
	}

	// Decide.
	if code, _, _ := h.do("POST", "/waste/requests/"+a+"/reject", "boss", map[string]any{"note": " "}); code != 400 {
		t.Errorf("reject without a reason: %d", code)
	}
	if code, res, _ := h.do("POST", "/waste/requests/"+a+"/approve", "boss", nil); code != 200 || res["status"] != "approved" {
		t.Fatalf("approve: %d %v", code, res)
	}
	if code, _, _ := h.do("POST", "/waste-requests/"+b+"/reject", "admin", map[string]any{"note": "Still sellable"}); code != 200 {
		t.Fatalf("portal reject: %d", code)
	}
	if strings.Join(bc.decided, "|") != a+" approved by Rudo Ncube |"+b+" rejected by Head Office Still sellable" {
		t.Fatalf("decided %q", bc.decided)
	}

	// Portal list: Harare days.
	bc.filters = nil
	if code, _, list := h.do("GET", "/waste-requests?status=pending&store_id="+storeID+"&from=2026-12-01&to=2026-12-14", "admin", nil); code != 200 || len(list) != 1 {
		t.Fatalf("portal: %d %v", code, list)
	}
	if f := bc.filters[0]; f.StoreNo != "101" || f.Status != "pending" || f.From != "2026-11-30T22:00:00Z" || f.To != "2026-12-14T22:00:00Z" {
		t.Fatalf("filter %+v", f)
	}
	if code, _, _ := h.do("GET", "/waste-requests", "boss", nil); code != 401 && code != 403 {
		t.Errorf("counter on the portal's route: %d", code)
	}

	// LS Central: no waste requests.
	h.r = build(nil)
	if code, body, _ := h.do("GET", "/waste/stores", "staff", nil); code != 501 || body["code"] != "waste_unsupported" {
		t.Errorf("LS: %d %v", code, body)
	}
}

// A shared device tied to a store: its people tap in on no count, and it decides only its own store's requests.
func TestWasteOnSharedDevice(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	authSvc := auth.NewService(db, nil, "test-secret-test-secret-test-secret", 10, 3)
	storeID := uuid.NewString()
	db.Exec(`INSERT INTO stores (id, store_code, store_name, ls_store_code) VALUES (?, 'S1', 'Msasa', '101'), (?, 'S2', 'Borrowdale', '102')`, storeID, uuid.NewString())
	admin := uuid.NewString()
	boss, _ := devices.CreateCounter(ctx, db, "Rudo Ncube", "+263771000021", devices.Permissions{ApproveWaste: true})
	dev, _ := devices.Enrol(ctx, db, devices.EnrolRequest{Name: "Back door", InstallID: "install-9", StoreID: &storeID}, admin)
	devices.LinkTag(ctx, db, boss.ID, "04A1B2C3D4E5F7", "", admin, false)
	if who, err := devices.Identify(ctx, db, dev, "04A1B2C3D4E5F7"); err != nil || !who.CanApproveWaste || who.CanReportWaste {
		t.Fatalf("tap: %+v %v", who, err)
	}
	if roster, _ := devices.Roster(ctx, db, dev); len(roster) != 1 || !roster[0].CanApproveWaste {
		t.Fatalf("roster: %+v", roster)
	}

	here, there := uuid.NewString(), uuid.NewString()
	bc := &fakeBC{requests: []vantage.WasteRequest{{ID: here, StoreNo: "101", Status: "pending"}, {ID: there, StoreNo: "102", Status: "pending"}}}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	waste.NewHandler(db, bc).RegisterCounterRoutes(r.Group("", middleware.RequireAuth(authSvc, auth.TokenCounter, auth.TokenDevice),
		middleware.ResolveCounter(db), middleware.RequireSessionCounter(db)))
	devTok, _ := authSvc.IssueDeviceToken(dev.ID, dev.TokenVersion, 365)
	h := &harness{t: t, r: r, tokens: map[string]string{"dev": devTok}}

	if code, _, list := h.do("GET", "/waste/pending", "dev", nil, middleware.HeaderCounterID, boss.ID); code != 200 || len(list) != 1 || list[0].(map[string]any)["id"] != here {
		t.Fatalf("pending: %d %v", code, list)
	}
	if code, _, _ := h.do("POST", "/waste/requests/"+there+"/approve", "dev", nil, middleware.HeaderCounterID, boss.ID); code != 403 || len(bc.decided) != 0 {
		t.Errorf("another store's request: %d %v", code, bc.decided)
	}
	if code, _, _ := h.do("POST", "/waste/requests/"+here+"/approve", "dev", nil, middleware.HeaderCounterID, boss.ID); code != 200 {
		t.Errorf("own store's request: %d", code)
	}
}
