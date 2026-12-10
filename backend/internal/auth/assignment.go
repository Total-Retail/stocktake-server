package auth

import (
	"context"

	"gorm.io/gorm"
)

// 11 Oct 2026 (Wyne) — only counters an admin put on a stock count may log in, and a
// counter may open only the sessions it is on. Before, any phone number that received
// an OTP became a counter, and a counter could read and post to any session.

// CounterMayLogIn reports whether the mobile number belongs to a counter that is active
// on at least one session, or one allowed to print labels (24 Nov 2026) or check
// receipts at the exit (29 Nov 2026).
func CounterMayLogIn(ctx context.Context, db *gorm.DB, mobile string) (bool, error) {
	var n int64
	err := db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM counters c
		WHERE c.mobile_number = ?
		  AND (c.can_print_labels OR c.can_check_receipts OR EXISTS (
		        SELECT 1 FROM session_counters sc WHERE sc.counter_id = c.id AND sc.active))`, mobile).Scan(&n).Error
	return n > 0, err
}

// CounterCanPrintLabels reports whether the counter may use Label Printing.
func CounterCanPrintLabels(ctx context.Context, db *gorm.DB, counterID string) (bool, error) {
	var n int64
	err := db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM counters WHERE id::text = ? AND can_print_labels`, counterID).Scan(&n).Error
	return n > 0, err
}

// CounterCanCheckReceipts reports whether the counter may use Receipt Check (29 Nov 2026).
func CounterCanCheckReceipts(ctx context.Context, db *gorm.DB, counterID string) (bool, error) {
	var n int64
	err := db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM counters WHERE id::text = ? AND can_check_receipts`, counterID).Scan(&n).Error
	return n > 0, err
}

// CounterAssigned reports whether the counter is active on the session.
func CounterAssigned(ctx context.Context, db *gorm.DB, sessionID, counterID string) (bool, error) {
	var n int64
	err := db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM session_counters
		WHERE session_id = ? AND counter_id = ? AND active`, sessionID, counterID).Scan(&n).Error
	return n > 0, err
}
