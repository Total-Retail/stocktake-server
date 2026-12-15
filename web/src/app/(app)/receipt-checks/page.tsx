'use client'

// Receipt checks (29 Nov 2026): what security / loss control found when they checked
// customers' receipts at the exit with the Vantage Suite app. The checks are kept in
// Business Central (Vantage Retail); this page reads them through the server.

import { Fragment, useEffect, useMemo, useState } from 'react'
import { receiptChecks, stores as storesApi } from '@/lib/api'
import { useErp } from '@/lib/erp'
import type { ReceiptCheck, Store } from '@/types'
import { Badge, Button, Card, CardBody, CardHeader, Empty, Spinner, StatCard } from '@/components/ui'

const OUTCOME: Record<string, { label: string; color: 'green' | 'red' | 'yellow' | 'gray' }> = {
  verified:          { label: 'Verified',          color: 'green' },
  discrepancy:       { label: 'Discrepancy',       color: 'red' },
  receipt_not_found: { label: 'Receipt not found', color: 'yellow' },
}

const RESOLUTION: Record<string, string> = {
  paid_at_till: 'Paid at the till',
  items_left:   'Items left behind',
  released:     'Let go',
  escalated:    'Escalated',
  till_error:   'Till error',
}

const WARNING: Record<string, string> = {
  voided:          'Voided sale',
  not_a_sale:      'Not a sale',
  already_checked: 'Checked before',
  other_store:     'Other store',
  old_receipt:     'Old receipt',
  refunded:        'Refunded items',
  offline_lookup:  'Checked offline',
  blind_check:     'Blind check',
}

const LINE_STATUS: Record<string, { label: string; color: 'green' | 'red' | 'yellow' | 'gray' }> = {
  ok:          { label: 'OK',              color: 'green' },
  short:       { label: 'Short',           color: 'yellow' },
  over:        { label: 'More than paid',  color: 'red' },
  not_checked: { label: 'Not checked',     color: 'gray' },
  extra:       { label: 'Not on receipt',  color: 'red' },
}

function isoDay(d: Date) {
  const off = d.getTimezoneOffset()
  return new Date(d.getTime() - off * 60000).toISOString().slice(0, 10)
}

function when(s: string | null) {
  if (!s) return '—'
  return new Date(s).toLocaleString('en-GB', { day: '2-digit', month: 'short', hour: '2-digit', minute: '2-digit' })
}

function money(v: number, cur: string) {
  return `${cur || ''} ${v.toFixed(2)}`.trim()
}

function qty(v: number) {
  return Number.isInteger(v) ? String(v) : v.toFixed(3)
}

export default function ReceiptChecksPage() {
  const erp = useErp()
  const today = new Date()
  const weekAgo = new Date(today.getTime() - 6 * 86400000)
  const [filters, setFilters] = useState({ store_id: '', from: isoDay(weekAgo), to: isoDay(today), outcome: '', receipt_no: '' })
  const [list, setList]       = useState<ReceiptCheck[]>([])
  const [stores, setStores]   = useState<Store[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError]     = useState('')
  const [open, setOpen]       = useState<string | null>(null)
  const [detail, setDetail]   = useState<Record<string, ReceiptCheck>>({})

  async function load(f = filters) {
    setLoading(true)
    setError('')
    try {
      setList(await receiptChecks.list(f))
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : 'Failed to load receipt checks')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    storesApi.list().then(s => setStores((s ?? []).filter(x => x.active && x.ls_store_code))).catch(() => {})
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  async function toggle(c: ReceiptCheck) {
    if (open === c.id) { setOpen(null); return }
    setOpen(c.id)
    if (!detail[c.id]) {
      try {
        const d = await receiptChecks.get(c.id)
        setDetail(p => ({ ...p, [c.id]: d }))
      } catch (err: unknown) {
        setError(err instanceof Error ? err.message : 'Could not load the check')
      }
    }
  }

  const stats = useMemo(() => {
    const cur = list.find(c => c.currency_code)?.currency_code ?? ''
    return {
      total: list.length,
      verified: list.filter(c => c.outcome === 'verified').length,
      discrepancy: list.filter(c => c.outcome === 'discrepancy').length,
      notFound: list.filter(c => c.outcome === 'receipt_not_found').length,
      flagged: list.filter(c => c.warnings.some(w => w === 'already_checked' || w === 'voided' || w === 'not_a_sale')).length,
      loss: list.reduce((s, c) => s + (c.loss_value || 0), 0),
      cur,
    }
  }, [list])

  if (erp.backend === 'ls') {
    return (
      <div className="p-6">
        <h1 className="text-xl font-semibold text-gray-900">Receipt checks</h1>
        <p className="text-sm text-gray-500 mt-2">Receipt checks need a Vantage (Business Central) server; this server uses LS Central.</p>
      </div>
    )
  }

  const input = 'px-2 py-1.5 border border-gray-300 rounded-md text-sm focus:outline-none focus:ring-2 focus:ring-teal-500'

  return (
    <div className="p-6 space-y-6">
      <div>
        <h1 className="text-xl font-semibold text-gray-900">Receipt checks</h1>
        <p className="text-sm text-gray-500 mt-0.5">
          Receipts checked at the exit by security / loss control on the Vantage Suite app. Kept in {erp.label}.
        </p>
      </div>

      {error && <div className="bg-red-50 border border-red-200 text-red-700 text-sm px-4 py-3 rounded-lg">{error}</div>}

      <Card>
        <CardBody>
          <form onSubmit={e => { e.preventDefault(); setOpen(null); load() }} className="flex flex-wrap items-end gap-3">
            <label className="text-xs text-gray-500">
              Store
              <select value={filters.store_id} onChange={e => setFilters(p => ({ ...p, store_id: e.target.value }))}
                className={`block mt-1 w-48 ${input}`}>
                <option value="">All stores</option>
                {stores.map(s => <option key={s.id} value={s.id}>{s.store_name}</option>)}
              </select>
            </label>
            <label className="text-xs text-gray-500">
              From
              <input type="date" value={filters.from} onChange={e => setFilters(p => ({ ...p, from: e.target.value }))}
                className={`block mt-1 ${input}`} />
            </label>
            <label className="text-xs text-gray-500">
              To
              <input type="date" value={filters.to} onChange={e => setFilters(p => ({ ...p, to: e.target.value }))}
                className={`block mt-1 ${input}`} />
            </label>
            <label className="text-xs text-gray-500">
              Outcome
              <select value={filters.outcome} onChange={e => setFilters(p => ({ ...p, outcome: e.target.value }))}
                className={`block mt-1 w-44 ${input}`}>
                <option value="">Any</option>
                {Object.entries(OUTCOME).map(([k, v]) => <option key={k} value={k}>{v.label}</option>)}
              </select>
            </label>
            <label className="text-xs text-gray-500">
              Receipt no.
              <input value={filters.receipt_no} onChange={e => setFilters(p => ({ ...p, receipt_no: e.target.value }))}
                className={`block mt-1 w-36 ${input}`} />
            </label>
            <Button type="submit" size="sm" loading={loading}>Show</Button>
          </form>
        </CardBody>
      </Card>

      <div className="grid grid-cols-2 md:grid-cols-5 gap-4">
        <StatCard label="Checks" value={stats.total} />
        <StatCard label="Verified" value={stats.verified} />
        <StatCard label="Discrepancies" value={stats.discrepancy} sub={stats.flagged ? `${stats.flagged} receipt(s) flagged` : undefined} />
        <StatCard label="Receipt not found" value={stats.notFound} />
        <StatCard label="Value not paid for" value={money(stats.loss, stats.cur)} sub="items over or not on the receipt" />
      </div>

      <Card>
        <CardHeader>
          <h2 className="text-sm font-semibold text-gray-700">Checks</h2>
        </CardHeader>
        <CardBody className="p-0">
          {loading ? (
            <div className="flex justify-center py-12"><Spinner /></div>
          ) : list.length === 0 ? (
            <Empty message="No receipt checks for these filters." />
          ) : (
            <table className="w-full text-sm">
              <thead className="bg-gray-50 border-b border-gray-100">
                <tr>
                  {['When', 'Store', 'Receipt', 'Checked by', 'Outcome', 'Warnings', 'Not paid for'].map(h => (
                    <th key={h} className="px-4 py-3 text-left text-xs font-medium text-gray-500 uppercase tracking-wide">{h}</th>
                  ))}
                </tr>
              </thead>
              <tbody className="divide-y divide-gray-50">
                {list.map(c => {
                  const d = detail[c.id]
                  const o = OUTCOME[c.outcome] ?? { label: c.outcome, color: 'gray' as const }
                  return (
                    <Fragment key={c.id}>
                      <tr className="hover:bg-gray-50 cursor-pointer" onClick={() => toggle(c)}>
                        <td className="px-4 py-3 text-gray-600 whitespace-nowrap">{when(c.completed_at)}</td>
                        <td className="px-4 py-3 text-gray-700">{c.store_name}</td>
                        <td className="px-4 py-3">
                          <div className="font-medium text-gray-900">{c.receipt_no || c.receipt_ref}</div>
                          {c.receipt_found && (
                            <div className="text-xs text-gray-400">
                              {money(c.receipt_total, c.currency_code)} · {when(c.receipt_at)}
                              {c.receipt_store_name && c.receipt_store_name !== c.store_name ? ` · ${c.receipt_store_name}` : ''}
                            </div>
                          )}
                        </td>
                        <td className="px-4 py-3 text-gray-700">
                          {c.checker_name}
                          {c.device_name && <div className="text-xs text-gray-400">{c.device_name}</div>}
                        </td>
                        <td className="px-4 py-3">
                          <Badge color={o.color}>{o.label}</Badge>
                          {c.resolution && <div className="text-xs text-gray-500 mt-1">{RESOLUTION[c.resolution] ?? c.resolution}</div>}
                        </td>
                        <td className="px-4 py-3">
                          <div className="flex flex-wrap gap-1">
                            {c.warnings.map(w => (
                              <Badge key={w} color={w === 'already_checked' || w === 'voided' || w === 'not_a_sale' ? 'red' : w === 'blind_check' ? 'gray' : 'yellow'}>
                                {WARNING[w] ?? w}
                              </Badge>
                            ))}
                          </div>
                        </td>
                        <td className="px-4 py-3 text-right whitespace-nowrap">
                          {c.loss_value > 0 ? <span className="font-medium text-red-700">{money(c.loss_value, c.currency_code)}</span>
                            : <span className="text-gray-300">—</span>}
                        </td>
                      </tr>
                      {open === c.id && (
                        <tr>
                          <td colSpan={7} className="bg-gray-50 px-6 py-4">
                            {!d ? <Spinner size="sm" /> : (
                              <div className="space-y-3">
                                <div className="text-xs text-gray-500">
                                  {d.check_no} · {d.items_seen} of {d.items_on_receipt} item(s) seen
                                  {d.over_qty > 0 && ` · ${qty(d.over_qty)} more than paid`}
                                  {d.extra_qty > 0 && ` · ${qty(d.extra_qty)} not on the receipt`}
                                  {d.short_qty > 0 && ` · ${qty(d.short_qty)} short`}
                                  {d.started_at && ` · started ${when(d.started_at)}`}
                                </div>
                                {d.notes && <div className="text-sm text-gray-700">“{d.notes}”</div>}
                                <table className="w-full text-xs bg-white rounded-md border border-gray-100">
                                  <thead>
                                    <tr className="text-gray-500">
                                      {['Item', 'Barcode', 'On receipt', 'Seen', 'Status', 'Price', 'Not paid for'].map(h => (
                                        <th key={h} className="px-3 py-2 text-left font-medium">{h}</th>
                                      ))}
                                    </tr>
                                  </thead>
                                  <tbody className="divide-y divide-gray-50">
                                    {(d.lines ?? []).map(l => {
                                      const st = LINE_STATUS[l.kind === 'extra' ? 'extra' : l.status] ?? { label: l.status, color: 'gray' as const }
                                      return (
                                        <tr key={l.line_no}>
                                          <td className="px-3 py-2">
                                            <div className="text-gray-900">{l.description || l.item_no || '—'}</div>
                                            {l.item_no && <div className="text-gray-400">{l.item_no}{l.variant_code ? ` / ${l.variant_code}` : ''}</div>}
                                          </td>
                                          <td className="px-3 py-2 text-gray-500">{l.barcode}</td>
                                          <td className="px-3 py-2">{l.kind === 'extra' ? '—' : qty(l.receipt_qty)}</td>
                                          <td className="px-3 py-2">{qty(l.seen_qty)}</td>
                                          <td className="px-3 py-2"><Badge color={st.color}>{st.label}</Badge></td>
                                          <td className="px-3 py-2 text-gray-500">{l.unit_price ? money(l.unit_price, d.currency_code) : '—'}</td>
                                          <td className="px-3 py-2">{l.loss_value > 0 ? money(l.loss_value, d.currency_code) : ''}</td>
                                        </tr>
                                      )
                                    })}
                                  </tbody>
                                </table>
                              </div>
                            )}
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  )
                })}
              </tbody>
            </table>
          )}
        </CardBody>
      </Card>
    </div>
  )
}
