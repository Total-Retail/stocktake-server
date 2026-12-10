package vantage

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const storeGUID = "99999999-8888-7777-6666-555555555555"

func TestFindReceiptsFiltersByBarcodeOrNumber(t *testing.T) {
	f, c := newLabelFake(t, func(w http.ResponseWriter, r *http.Request, body string) {
		writeJSON(w, http.StatusOK, map[string]any{"value": []any{map[string]any{
			"id": "r1", "receiptNo": "R0001", "storeNo": "5002", "transactionType": "Sale",
			"transactionDateTime": "2026-11-29T08:00:00Z", "exitCheckCount": 0,
			"receiptLines": []any{map[string]any{"lineNo": 10000, "itemNo": "1001", "barcode": "6001", "barcodes": "6001|6002", "quantity": 2}},
		}}})
	})
	got, err := c.FindReceipts(context.Background(), "R'0001")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Lines) != 1 || got[0].Lines[0].Barcodes != "6001|6002" {
		t.Fatalf("got %+v", got)
	}
	r := f.reqs[0]
	if r.Path != companyPath+"/receipts" || r.Filter != "receiptBarcode eq 'R''0001' or receiptNo eq 'R''0001'" ||
		!strings.Contains(r.RawQuery, "$expand=receiptLines") {
		t.Fatalf("request %s ? %s (filter %q)", r.Path, r.RawQuery, r.Filter)
	}
}

func TestRecordExitCheckFindsStoreOnceAndSendsCheckJSON(t *testing.T) {
	f, c := newLabelFake(t, func(w http.ResponseWriter, r *http.Request, body string) {
		if strings.HasSuffix(r.URL.Path, "/retailStores") {
			writeJSON(w, http.StatusOK, map[string]any{"value": []any{map[string]any{"id": storeGUID, "storeNo": "5002"}}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"value": `{"result":"recorded","id":"c1","checkNo":"EXC0001","outcome":"discrepancy","receiptFound":true,"receiptNo":"R0001","lossValue":4.5,"currencyCode":"USD"}`})
	})
	in := ExitCheckIn{ClientCheckID: "6f9619ff-8b86-d011-b42d-00c04fc964ff", ReceiptID: "r1", StoreNo: "5002",
		CheckerName: "Guard", Outcome: "discrepancy", Resolution: "paidAtTill",
		Extras: []ExitCheckExtra{{Barcode: "6009", Quantity: 1}}}
	for i := 0; i < 2; i++ {
		res, err := c.RecordExitCheck(context.Background(), in)
		if err != nil || res.CheckNo != "EXC0001" || res.LossValue != 4.5 {
			t.Fatalf("res %+v err %v", res, err)
		}
	}
	// One store lookup, two actions.
	if len(f.reqs) != 3 || f.reqs[0].Filter != "storeNo eq '5002'" {
		t.Fatalf("requests %+v", f.reqs)
	}
	a := f.reqs[1]
	if a.Method != http.MethodPost || a.Path != companyPath+"/retailStores("+storeGUID+")/Microsoft.NAV.recordExitCheck" {
		t.Fatalf("action %s %s", a.Method, a.Path)
	}
	var params map[string]string
	if err := json.Unmarshal([]byte(a.Body), &params); err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(params["checkJson"]), &sent); err != nil {
		t.Fatalf("checkJson %q: %v", params["checkJson"], err)
	}
	if sent["clientCheckId"] != in.ClientCheckID || sent["resolution"] != "paidAtTill" {
		t.Fatalf("sent %v", sent)
	}
	// Empty lists go as [] (BC's JSON reader is happier with arrays than null).
	if l, ok := sent["lines"].([]any); !ok || len(l) != 0 {
		t.Fatalf("lines sent as %v", sent["lines"])
	}
}

func TestRecordExitCheckUnknownStoreIsRefusal(t *testing.T) {
	_, c := newLabelFake(t, func(w http.ResponseWriter, r *http.Request, body string) {
		writeJSON(w, http.StatusOK, map[string]any{"value": []any{}})
	})
	_, err := c.RecordExitCheck(context.Background(), ExitCheckIn{StoreNo: "X"})
	if _, ok := err.(*APIError); !ok {
		t.Fatalf("err %v, want *APIError", err)
	}
}

func TestListExitChecksFilter(t *testing.T) {
	f, c := newLabelFake(t, func(w http.ResponseWriter, r *http.Request, body string) {
		writeJSON(w, http.StatusOK, map[string]any{"value": []any{}})
	})
	if _, err := c.ListExitChecks(context.Background(), ExitCheckFilter{StoreNo: "5002", Outcome: "discrepancy",
		From: "2026-11-22T22:00:00Z", To: "2026-11-29T22:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	want := "storeNo eq '5002' and outcome eq 'discrepancy' and completedAt ge 2026-11-22T22:00:00Z and completedAt lt 2026-11-29T22:00:00Z"
	if f.reqs[0].Filter != want {
		t.Fatalf("filter %q", f.reqs[0].Filter)
	}
}
