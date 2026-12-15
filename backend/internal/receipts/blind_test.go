package receipts

import (
	"testing"

	"github.com/totalretail/stocktake/internal/vantage"
)

// The lookup tells the app whether to check blind; the lines still come with it, so the
// app can compare after Done even if the network drops in between.
func TestViewBlind(t *testing.T) {
	r := vantage.Receipt{ID: "r1", ReceiptNo: "R1", StoreNo: "S1", TransactionType: "Sale",
		Lines: []vantage.ReceiptLine{{LineNo: 10000, ItemNo: "1001", Barcode: "600", Quantity: 2}}}
	at := &StoreView{ID: "s", StoreName: "Spar One", VantageStoreNo: "S1"}
	for _, blind := range []bool{true, false} {
		v := NewHandler(nil, nil, 0, blind).view(r, at, map[string]string{"S1": "Spar One"})
		if v.Blind != blind || len(v.Lines) != 1 || len(v.Warnings) != 0 {
			t.Errorf("blind=%v: got blind %v, %d lines, warnings %v", blind, v.Blind, len(v.Lines), v.Warnings)
		}
	}
	if !warningCodes["blind_check"] {
		t.Error("blind_check must pass through to Business Central with the check")
	}
}
