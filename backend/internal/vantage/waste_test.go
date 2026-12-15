package vantage

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRecordWasteSendsTheRequestAsWasteJSON(t *testing.T) {
	f, c := newLabelFake(t, func(w http.ResponseWriter, r *http.Request, body string) {
		if strings.HasSuffix(r.URL.Path, "/retailStores") {
			writeJSON(w, http.StatusOK, map[string]any{"value": []any{map[string]any{"id": storeGUID, "storeNo": "101"}}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"value": `{"result":"recorded","id":"w1","requestNo":7,"status":"pending","itemNo":"1001","description":"Milk"}`})
	})
	res, err := c.RecordWaste(context.Background(), WasteIn{StoreNo: "101", ClientID: "6f9619ff-8b86-d011-b42d-00c04fc964ff",
		Barcode: "6001", Quantity: 1.5, ReasonCode: "BROKEN", ReportedByID: "p1", ReportedBy: "Tendai"})
	if err != nil || res.RequestNo != 7 || res.Status != "pending" {
		t.Fatalf("res %+v err %v", res, err)
	}
	a := f.reqs[1]
	if a.Path != companyPath+"/retailStores("+storeGUID+")/Microsoft.NAV.recordWaste" {
		t.Fatalf("action %s", a.Path)
	}
	var params map[string]string
	json.Unmarshal([]byte(a.Body), &params)
	var sent map[string]any
	if err := json.Unmarshal([]byte(params["wasteJson"]), &sent); err != nil {
		t.Fatalf("wasteJson %q: %v", params["wasteJson"], err)
	}
	if _, has := sent["storeNo"]; has || sent["quantity"] != 1.5 || sent["reportedById"] != "p1" || sent["clientId"] == nil {
		t.Fatalf("sent %v", sent)
	}
}

func TestListWasteRequestsFilter(t *testing.T) {
	f, c := newLabelFake(t, func(w http.ResponseWriter, r *http.Request, body string) {
		writeJSON(w, http.StatusOK, map[string]any{"value": []any{}})
	})
	if list, err := c.ListWasteRequests(context.Background(), WasteFilter{Status: "pending", StoreNo: "101", ReportedByID: "p1",
		From: "2026-12-01T22:00:00Z", To: "2026-12-14T22:00:00Z"}); err != nil || len(list) != 0 {
		t.Fatalf("%v %v", list, err)
	}
	want := "status eq 'pending' and storeNo eq '101' and reportedById eq 'p1' and reportedAt ge 2026-12-01T22:00:00Z and reportedAt lt 2026-12-14T22:00:00Z"
	if f.reqs[0].Filter != want {
		t.Fatalf("filter %q", f.reqs[0].Filter)
	}
}

func TestDecideWasteCallsTheBoundAction(t *testing.T) {
	f, c := newLabelFake(t, func(w http.ResponseWriter, r *http.Request, body string) {
		if strings.HasSuffix(r.URL.Path, ".reject") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "Application_DialogException", "message": "Waste request 7 is already posted by Rudo."}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"value": `{"result":"approved","status":"posted","postedDocumentNo":"WST0001"}`})
	})
	res, err := c.DecideWaste(context.Background(), storeGUID, true, "b1", "Rudo", "")
	if err != nil || res.PostedDocumentNo != "WST0001" {
		t.Fatalf("%+v %v", res, err)
	}
	if f.reqs[0].Path != companyPath+"/wasteRequests("+storeGUID+")/Microsoft.NAV.approve" || !strings.Contains(f.reqs[0].Body, `"approverName":"Rudo"`) {
		t.Fatalf("%+v", f.reqs[0])
	}
	_, err = c.DecideWaste(context.Background(), storeGUID, false, "b1", "Rudo", "no")
	if e, ok := err.(*APIError); !ok || !strings.Contains(e.Message, "already posted") {
		t.Fatalf("refusal: %v", err)
	}
	if _, err := c.DecideWaste(context.Background(), "x') or (1 eq 1", true, "b", "R", ""); err == nil {
		t.Fatal("an id that is no GUID must not reach Business Central")
	}
}
