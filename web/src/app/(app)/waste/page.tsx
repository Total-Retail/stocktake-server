'use client'

// Waste (14 Dec 2026): damaged, broken and expired stock staff reported on the Vantage Suite
// app. Approve or reject it here (or on the app, or in Business Central); the table below the
// figures adds up what is shown by reason, store or person. The requests are kept in
// Business Central (Vantage Retail); stock moves only when an approved one is posted there.

import { useEffect, useMemo, useState } from 'react'
import { stores as storesApi, wasteRequests } from '@/lib/api'
import { useErp } from '@/lib/erp'
import type { Store, WasteRequest, WasteStatus } from '@/types'
import { Badge, Button, Card, CardBody, CardHeader, Empty, Spinner, StatCard } from '@/components/ui'

const STATUS: Record<WasteStatus, { label: string; color: 'green' | 'red' | 'yellow' | 'gray' }> = {
  pending:  { label: 'Pending',  color: 'yellow' },
  approved: { label: 'Approved', color: 'green' },
  rejected: { label: 'Rejected', color: 'gray' },
  posted:   { label: 'Posted',   color: 'green' },
}

const GROUPS = {
  reason:      'Reason',
  store_name:  'Store',
  description: 'Item',
  reported_by: 'Reported by',
} as const
type GroupBy = keyof typeof GROUPS

function isoDay(d: Date) {
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 10)
}

function when(s: string | null) {
  if (!s) return '—'
  return new Date(s).toLocaleString('en-GB', { day: '2-digit', month: 'short', hour: '2-digit', minute: '2-digit' })
}

function qty(v: number) {
  return Number.isInteger(v) ? String(v) : v.toFixed(3)
}

export default function WastePage() {
  const erp = useErp()
  const today = new Date()
  const [filters, setFilters] = useState({ store_id: '', status: '', from: isoDay(new Date(today.getTime() - 29 * 86400000)), to: isoDay(today) })
  const [groupBy, setGroupBy] = useState<GroupBy>('reason')
  const [list, setList]       = useState<WasteRequest[]>([])
  const [stores, setStores]   = useState<Store[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError]     = useState('')
  const [busy, setBusy]       = useState<string | null>(null)

  async function load() {
    setLoading(true)
    setError('')
    try {
      setList((await wasteRequests.list(filters)) ?? [])
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : 'Failed to load waste')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    storesApi.list().then(s => setStores((s ?? []).filter(x => x.active && x.ls_store_code))).catch(() => {})
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  async function decide(w: WasteRequest, approve: boolean) {
    let note = ''
    if (!approve) {
      note = (window.prompt(`Why is ${qty(w.quantity)} x ${w.description} rejected?`) ?? '').trim()
      if (!note) return
    }
    setBusy(w.id)
    setError('')
    try {
      await wasteRequests.decide(w.id, approve, note)
      await load()
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : 'Could not save the decision')
    } finally {
      setBusy(null)
    }
  }

  const stats = useMemo(() => {
    const sum = (s: WasteStatus) => list.filter(w => w.status === s)
    const cost = (l: WasteRequest[]) => l.reduce((t, w) => t + w.cost_amount, 0)
    return (Object.keys(STATUS) as WasteStatus[]).map(s => ({ status: s, count: sum(s).length, cost: cost(sum(s)) }))
  }, [list])

  // What was lost: rejected requests are not waste.
  const groups = useMemo(() => {
    const m = new Map<string, { count: number; quantity: number; cost: number }>()
    for (const w of list) {
      if (w.status === 'rejected') continue
      const g = m.get(w[groupBy]) ?? { count: 0, quantity: 0, cost: 0 }
      m.set(w[groupBy], { count: g.count + 1, quantity: g.quantity + w.quantity, cost: g.cost + w.cost_amount })
    }
    return Array.from(m.entries()).sort((a, b) => b[1].cost - a[1].cost)
  }, [list, groupBy])

  if (erp.backend === 'ls') {
    return (
      <div className="p-6">
        <h1 className="text-xl font-semibold text-gray-900">Waste</h1>
        <p className="text-sm text-gray-500 mt-2">Waste reporting needs a Vantage (Business Central) server; this server uses LS Central.</p>
      </div>
    )
  }

  const input = 'px-2 py-1.5 border border-gray-300 rounded-md text-sm focus:outline-none focus:ring-2 focus:ring-teal-500'
  const th = 'px-4 py-3 text-left text-xs font-medium text-gray-500 uppercase tracking-wide'

  return (
    <div className="p-6 space-y-6">
      <div>
        <h1 className="text-xl font-semibold text-gray-900">Waste</h1>
        <p className="text-sm text-gray-500 mt-0.5">
          Damaged, broken and expired stock reported on the Vantage Suite app. Kept in {erp.label}.
        </p>
      </div>

      {error && <div className="bg-red-50 border border-red-200 text-red-700 text-sm px-4 py-3 rounded-lg">{error}</div>}

      <Card>
        <CardBody>
          <form onSubmit={e => { e.preventDefault(); load() }} className="flex flex-wrap items-end gap-3">
            <label className="text-xs text-gray-500">
              Store
              <select value={filters.store_id} onChange={e => setFilters(p => ({ ...p, store_id: e.target.value }))}
                className={`block mt-1 w-48 ${input}`}>
                <option value="">All stores</option>
                {stores.map(s => <option key={s.id} value={s.id}>{s.store_name}</option>)}
              </select>
            </label>
            <label className="text-xs text-gray-500">
              Status
              <select value={filters.status} onChange={e => setFilters(p => ({ ...p, status: e.target.value }))}
                className={`block mt-1 w-36 ${input}`}>
                <option value="">Any</option>
                {Object.entries(STATUS).map(([k, v]) => <option key={k} value={k}>{v.label}</option>)}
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
            <Button type="submit" size="sm" loading={loading}>Show</Button>
          </form>
        </CardBody>
      </Card>

      <div className="grid grid-cols-2 md:grid-cols-4 gap-4">
        {stats.map(s => <StatCard key={s.status} label={STATUS[s.status].label} value={s.count} sub={`cost ${s.cost.toFixed(2)}`} />)}
      </div>

      <Card>
        <CardHeader>
          <h2 className="text-sm font-semibold text-gray-700">Requests</h2>
        </CardHeader>
        <CardBody className="p-0 overflow-x-auto">
          {loading ? (
            <div className="flex justify-center py-12"><Spinner /></div>
          ) : list.length === 0 ? (
            <Empty message="No waste for these filters." />
          ) : (
            <table className="w-full text-sm">
              <thead className="bg-gray-50 border-b border-gray-100">
                <tr>{['Reported', 'Store', 'Item', 'Quantity', 'Cost', 'Reason', 'Status', ''].map(h => <th key={h} className={th}>{h}</th>)}</tr>
              </thead>
              <tbody className="divide-y divide-gray-50">
                {list.map(w => (
                  <tr key={w.id} className="hover:bg-gray-50 align-top">
                    <td className="px-4 py-3 text-gray-600 whitespace-nowrap">
                      {when(w.reported_at)}
                      <div className="text-xs text-gray-400">{w.reported_by}</div>
                    </td>
                    <td className="px-4 py-3 text-gray-700">{w.store_name}</td>
                    <td className="px-4 py-3">
                      <div className="font-medium text-gray-900">{w.description}</div>
                      <div className="text-xs text-gray-400">{w.item_no}{w.variant_code ? ` / ${w.variant_code}` : ''}</div>
                    </td>
                    <td className="px-4 py-3 whitespace-nowrap">
                      {qty(w.quantity)} {w.unit_of_measure_code}
                      {w.quantity !== w.reported_quantity && <div className="text-xs text-gray-400">reported {qty(w.reported_quantity)}</div>}
                    </td>
                    <td className="px-4 py-3 text-right">{w.cost_amount.toFixed(2)}</td>
                    <td className="px-4 py-3 text-gray-700">
                      {w.reason}
                      {w.note && <div className="text-xs text-gray-500">{w.note}</div>}
                    </td>
                    <td className="px-4 py-3">
                      <Badge color={STATUS[w.status]?.color ?? 'gray'}>{STATUS[w.status]?.label ?? w.status}</Badge>
                      {w.decided_by && <div className="text-xs text-gray-500 mt-1">{w.decided_by}{w.decision_note ? `: ${w.decision_note}` : ''}</div>}
                      {w.posted_document_no && <div className="text-xs text-gray-400">{w.posted_document_no}</div>}
                    </td>
                    <td className="px-4 py-3 whitespace-nowrap">
                      {w.status === 'pending' && (
                        <div className="flex gap-2">
                          <Button size="sm" loading={busy === w.id} disabled={busy !== null} onClick={() => decide(w, true)}>Approve</Button>
                          <Button size="sm" variant="secondary" disabled={busy !== null} onClick={() => decide(w, false)}>Reject</Button>
                        </div>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </CardBody>
      </Card>

      {groups.length > 0 && (
        <Card>
          <CardHeader>
            <label className="text-sm font-semibold text-gray-700 flex items-center gap-2">
              Waste by
              <select value={groupBy} onChange={e => setGroupBy(e.target.value as GroupBy)} className={`font-normal ${input}`}>
                {Object.entries(GROUPS).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
              </select>
            </label>
          </CardHeader>
          <CardBody className="p-0">
            <table className="w-full text-sm">
              <thead className="bg-gray-50 border-b border-gray-100">
                <tr>{[GROUPS[groupBy], 'Requests', 'Quantity', 'Cost'].map(h => <th key={h} className={th}>{h}</th>)}</tr>
              </thead>
              <tbody className="divide-y divide-gray-50">
                {groups.map(([name, g]) => (
                  <tr key={name}>
                    <td className="px-4 py-3 text-gray-900">{name || '—'}</td>
                    <td className="px-4 py-3">{g.count}</td>
                    <td className="px-4 py-3">{qty(g.quantity)}</td>
                    <td className="px-4 py-3">{g.cost.toFixed(2)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </CardBody>
        </Card>
      )}
    </div>
  )
}
