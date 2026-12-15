export interface Store {
  id: string
  store_code: string
  store_name: string
  ls_store_code: string
  location_code: string | null
  active: boolean
}

export interface Area {
  id: string
  store_id: string
  area_code: string
  area_name: string
}

export interface Aisle {
  id: string
  area_id: string
  aisle_code: string
  aisle_name: string
}

export interface Bin {
  id: string
  aisle_id: string
  bin_code: string
  bin_name: string
  barcode: string
  active: boolean
}

export type SessionStatus =
  | 'DRAFT'
  | 'ACTIVE'
  | 'PENDING_REVIEW'
  | 'POSTED'
  | 'REOPENED'
  | 'ABORTED'

export interface Session {
  id: string
  store_id: string
  stock_count_date: string
  type: string
  status: SessionStatus
  worksheet_no: string | null
  document_number: string | null
  document_checked_at: string | null
  export_file_path: string | null
  abort_reason: string | null
  aborted_at: string | null
  aborted_by: string | null
  created_by: string
  created_at: string
}

export interface Counter {
  id: string
  name: string
  mobile_number: string
  created_at: string
  // May use Label Printing in the Vantage Suite app (GET /counters, Staff page).
  can_print_labels?: boolean
  // May use Receipt Check (security / loss control at the exit), 29 Nov 2026.
  can_check_receipts?: boolean
  // May report damaged, broken or expired stock, and approve what others reported, 14 Dec 2026.
  can_report_waste?: boolean
  can_approve_waste?: boolean
  // The counter's NFC card (GET /counters only): set when one is linked.
  tag_uid?: string | null
  tag_label?: string | null
  tag_assigned_at?: string | null
  tag_last_used_at?: string | null
}

// A counting device enrolled for shared (NFC card) counting.
export interface Device {
  id: string
  name: string
  install_id: string
  store_id: string | null
  store_name: string | null
  model: string
  app_version: string
  active: boolean
  enrolled_by: string
  enrolled_by_name: string | null
  enrolled_at: string
  revoked_at: string | null
  last_seen_at: string | null
}

export interface TheoreticalStock {
  session_id: string
  item_no: string
  theoretical_qty: number
  unit_cost: number
}

// Counting
export interface CountLine {
  id: string
  session_id: string
  bin_id: string
  item_no: string
  counter_id: string
  quantity: number
  counted_at: string
  synced_at: string
  round_no: number
  client_uuid: string
}

export interface BinSubmission {
  id: string
  session_id: string
  bin_id: string
  counter_id: string
  submitted_at: string
}

// Variance & Audit
export type FlagStatus = 'PENDING' | 'ACCEPTED' | 'REJECTED'

export interface ConsolidatedLine {
  item_no: string
  barcode: string
  description: string
  counted_qty: number
  theoretical_qty: number
  variance: number
  variance_pct: number
  unit_cost: number
  variance_cost: number
  flagged: boolean
}

export interface AuditLine {
  item_no: string
  description: string
  bin_code: string
  counter_name: string
  quantity: number
  round_no: number
  counted_at: string
  auth_method: AuthMethod
  device_name: string | null
}

// How the counter on a count line was identified: own sign-in (phone + OTP) or an NFC
// card tapped on a shared device.
export type AuthMethod = 'OTP' | 'NFC'

export const AUTH_METHOD_LABELS: Record<string, string> = {
  OTP: 'Own sign-in',
  NFC: 'NFC card',
}

export interface VarianceFlag {
  id: string
  session_id: string
  item_no: string
  flagged_by: string
  flagged_at: string
  status: FlagStatus
}

// Settings
export interface VarianceSetting {
  id: string
  stock_count_type: string
  tolerance_pct: number
  updated_by: string | null
  updated_at: string
}

// Reporting
export interface CounterPerformance {
  counter_id: string
  counter_name: string
  mobile: string
  items_counted: number
  bins_completed: number
  recount_rate_pct: number
  recount_accepted: number
  recount_rejected: number
  last_activity: string
  auth_methods: string
  devices_used: number
  count_lines: number
}

// One device's share of a session (device_id null: counters on their own sign-in).
export interface DeviceActivity {
  device_id: string | null
  device_name: string
  auth_method: AuthMethod
  count_lines: number
  items_counted: number
  bins_counted: number
  counter_count: number
  counters: string
  first_count: string | null
  last_count: string | null
}

export interface HourlyActivity {
  counter_id: string
  hour: number
  count: number
}

export interface SessionSummary {
  session_id: string
  total_items: number
  total_bins: number
  bins_completed: number
  total_counts: number
  counters: CounterPerformance[]
  hourly_activity: HourlyActivity[]
}

// Admin users
export interface AdminUser {
  id: string
  username: string
  full_name: string
  active: boolean
  is_super_admin: boolean
  created_at: string
}

// WebSocket events
export type WSEventType =
  | 'count.submitted'
  | 'bin.completed'
  | 'counter.connected'
  | 'counter.disconnected'
  | 'session.status_changed'

export interface WSEvent {
  type: WSEventType
  session_id: string
  payload: Record<string, unknown>
}

export interface StoreLayout {
  areas: Area[]
  aisles: Aisle[]
  bins: Bin[]
}

// ── Helper maps ────────────────────────────────────────────────────────────────

export const SESSION_TYPE_LABELS: Record<string, string> = {
  FLOOR:      'Floor',
  BAKERY:     'Bakery',
  BUTCHERY:   'Butchery',
  FRUIT_VEG:  'Fruit & Veg',
  DELI_COLD:  'Deli Cold',
  DELI_HOT:   'Deli Hot',
  QSR:        'QSR',
  RESTAURANT: 'Restaurant',
  PARTIAL:    'Partial',
}

export const SESSION_STATUS_LABELS: Record<SessionStatus, string> = {
  DRAFT:          'Draft',
  ACTIVE:         'Active',
  PENDING_REVIEW: 'Pending Review',
  POSTED:         'Posted',
  REOPENED:       'Reopened',
  ABORTED:        'Aborted',
}

export const SESSION_STATUS_COLOURS: Record<SessionStatus, string> = {
  DRAFT:          'bg-gray-100 text-gray-700',
  ACTIVE:         'bg-blue-100 text-blue-700',
  PENDING_REVIEW: 'bg-yellow-100 text-yellow-800',
  POSTED:         'bg-green-100 text-green-700',
  REOPENED:       'bg-orange-100 text-orange-700',
  ABORTED:        'bg-red-100 text-red-700',
}

// ── Receipt checks at the exit (29 Nov 2026, Vantage only) ──────────────────
// Kept in Business Central (Vantage Retail receiptExitChecks); GET /receipt-checks.
export type ReceiptCheckOutcome = 'verified' | 'discrepancy' | 'receipt_not_found'
export type ReceiptCheckResolution = '' | 'paid_at_till' | 'items_left' | 'released' | 'escalated' | 'till_error'

export interface ReceiptCheckLine {
  line_no: number
  kind: 'receipt' | 'extra'
  receipt_line_no: number
  item_no: string
  variant_code: string
  barcode: string
  description: string
  receipt_qty: number
  seen_qty: number
  // ok | short | over | not_checked (receipt lines); extra lines say extra
  status: string
  unit_price: number
  loss_value: number
}

export interface ReceiptCheck {
  id: string
  check_no: string
  receipt_id: string
  receipt_no: string
  receipt_ref: string
  receipt_found: boolean
  receipt_store_name: string
  receipt_at: string | null
  store_no: string
  store_name: string
  checker_id: string
  checker_name: string
  device_name: string
  started_at: string | null
  completed_at: string | null
  outcome: ReceiptCheckOutcome
  resolution: ReceiptCheckResolution
  notes: string
  // voided | not_a_sale | already_checked | other_store | old_receipt | refunded | offline_lookup
  warnings: string[]
  receipt_total: number
  items_on_receipt: number
  items_seen: number
  short_qty: number
  over_qty: number
  extra_qty: number
  loss_value: number
  currency_code: string
  lines?: ReceiptCheckLine[]
}

// Waste reported on the Vantage Suite app (GET /waste-requests), 14 Dec 2026.
export type WasteStatus = 'pending' | 'approved' | 'rejected' | 'posted'

export interface WasteRequest {
  id: string
  request_no: number
  status: WasteStatus
  store_no: string
  store_name: string
  item_no: string
  variant_code: string
  description: string
  barcode: string
  quantity: number
  reported_quantity: number
  unit_of_measure_code: string
  reason_code: string
  reason: string
  note: string
  cost_amount: number
  reported_by: string
  device_name: string
  reported_at: string | null
  decided_by: string
  decided_at: string | null
  decision_note: string
  posted_document_no: string
}
