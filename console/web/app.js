// StockCount Tenant Console — single page, no framework. Every value from the server is
// put on the page as text (h() never parses HTML).
'use strict';

const $app = document.getElementById('app');
let ME = null;

// ── helpers ────────────────────────────────────────────────────────────────
function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === null || v === undefined || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'class') el.className = v;
    else if (k === 'value') el.value = v;
    else if (k === 'checked') el.checked = !!v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const kid of kids.flat()) {
    if (kid === null || kid === undefined || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

class ApiError extends Error {
  constructor(status, body) { super(body.error || `Request failed (${status})`); this.status = status; this.problems = body.problems || []; }
}

async function api(method, path, body) {
  const res = await fetch('/api' + path, {
    method, credentials: 'same-origin',
    headers: { 'X-Console': '1', ...(body ? { 'Content-Type': 'application/json' } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  // A session that ended while working: back to sign-in (only once signed in, or it would loop).
  if (res.status === 401 && ME) { ME = null; loginView(); throw new ApiError(401, data); }
  if (!res.ok) throw new ApiError(res.status, data);
  return data;
}

function errBox(e) {
  if (!e) return null;
  const probs = e.problems && e.problems.length > 1 ? h('ul', {}, e.problems.map(p => h('li', {}, p))) : null;
  return h('div', { class: 'alert err' }, probs ? 'Please fix:' : e.message, probs);
}

function field(label, input, hint, wide) {
  return h('label', { class: 'f' + (wide ? ' wide' : '') }, label, input, hint ? h('span', { class: 'hint' }, hint) : null);
}

function when(s) {
  if (!s) return '—';
  return new Date(s).toLocaleString('en-GB', { day: '2-digit', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' });
}

const STATUS = { draft: ['Draft', ''], published: ['Live', 'green'], stopped: ['Stopped', 'amber'], removed: ['Removed', 'red'] };
function statusChip(s) { const [l, c] = STATUS[s] || [s, '']; return h('span', { class: 'chip ' + c }, l); }

function slugify(s) {
  return s.toLowerCase().normalize('NFKD').replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 30).replace(/-+$/, '');
}

function mount(...nodes) { $app.replaceChildren(...nodes); }

// ── layout and routing ─────────────────────────────────────────────────────
function shell(active, ...content) {
  const link = (href, text, key) => h('a', { href, class: active === key ? 'on' : '' }, text);
  return h('div', { class: 'shell' },
    h('aside', { class: 'side' },
      h('div', { class: 'brand' }, h('small', {}, 'Total Retail'), h('strong', {}, 'StockCount Console')),
      h('nav', {}, link('#/', 'Clients', 'clients'), link('#/new', 'New client', 'new'), link('#/settings', 'Settings', 'settings')),
      h('div', { class: 'who' }, 'Signed in as ', ME.user, h('br'),
        h('button', { class: 'btn ghost small', onclick: async () => { await api('POST', '/logout'); ME = null; route(); } }, 'Sign out'))),
    h('main', {}, content));
}

async function route() {
  if (!ME) {
    try { ME = await api('GET', '/me'); } catch (e) { return loginView(); }
  }
  const hash = location.hash.replace(/^#/, '') || '/';
  const m = hash.match(/^\/t\/([a-z0-9-]+)(?:\/(\w+))?$/);
  if (hash === '/new') return newClientView();
  if (hash === '/settings') return settingsView();
  if (m) return clientView(m[1], m[2] || 'overview');
  return clientsView();
}
window.addEventListener('hashchange', route);

// ── sign in ────────────────────────────────────────────────────────────────
async function loginView() {
  // No password yet: the first visit sets it.
  try {
    const s = await api('GET', '/setup');
    if (s.needed) return setupView(s.user || 'admin');
  } catch (e) { /* show the sign-in */ }
  const user = h('input', { type: 'text', autocomplete: 'username', value: 'admin' });
  const pw = h('input', { type: 'password', autocomplete: 'current-password' });
  const msg = h('div');
  const form = h('form', { class: 'card login', onsubmit: async ev => {
    ev.preventDefault();
    msg.replaceChildren();
    try { await api('POST', '/login', { username: user.value, password: pw.value }); ME = null; route(); }
    catch (e) { msg.replaceChildren(errBox(e)); }
  } },
    h('h1', {}, 'StockCount Tenant Console'), h('p', { class: 'sub' }, 'Total Retail staff only.'),
    field('Username', user), h('div', { class: 'hint' }), field('Password', pw), msg,
    h('div', { class: 'btns' }, h('button', { class: 'btn', type: 'submit' }, 'Sign in')));
  mount(form);
  pw.focus();
}

function setupView(username) {
  const pw = h('input', { type: 'password', autocomplete: 'new-password' });
  const pw2 = h('input', { type: 'password', autocomplete: 'new-password' });
  const msg = h('div');
  const form = h('form', { class: 'card login', onsubmit: async ev => {
    ev.preventDefault();
    msg.replaceChildren();
    if (pw.value !== pw2.value) { msg.replaceChildren(h('div', { class: 'alert err' }, 'The two passwords differ.')); return; }
    try { await api('POST', '/setup', { password: pw.value }); ME = null; route(); }
    catch (e) { msg.replaceChildren(errBox(e)); }
  } },
    h('h1', {}, 'StockCount Tenant Console'),
    h('p', { class: 'sub' }, `First sign-in: choose the password for the user ${username} (at least 12 characters).`),
    field('New password', pw), field('Again', pw2), msg,
    h('div', { class: 'btns' }, h('button', { class: 'btn', type: 'submit' }, 'Set password and sign in')));
  mount(form);
  pw.focus();
}

// ── clients ────────────────────────────────────────────────────────────────
async function clientsView() {
  const body = h('div', {}, 'Loading…');
  const rel = ME.currentRelease;
  const updateAll = h('button', { class: 'btn ghost', disabled: !rel, onclick: async () => {
    if (!confirm(`Move every live client to release ${rel}? Each is republished in turn.`)) return;
    try { const { jobId } = await api('POST', '/publish-all'); showJob(jobId, 'Update all clients'); }
    catch (e) { alert(e.message); }
  } }, 'Update all to ' + (rel || '—'));
  mount(shell('clients',
    h('div', { class: 'row' }, h('div', { class: 'grow' }, h('h1', {}, 'Clients'),
      h('p', { class: 'sub' }, `Each client has its own StockCount stack and address. Current release: ${rel || 'none built yet'}.`)),
      h('div', { class: 'btns' }, updateAll, h('a', { class: 'btn', href: '#/new' }, 'New client'))),
    h('div', { class: 'card' }, body), h('div', { id: 'job' })));
  try {
    const list = await api('GET', '/tenants');
    if (!list.length) { body.replaceChildren(h('p', { class: 'muted' }, 'No clients yet. Create the first one.')); return; }
    body.replaceChildren(h('table', {},
      h('thead', {}, h('tr', {}, ['Client', 'Address', 'Business Central', 'Release', 'Status'].map(t => h('th', {}, t)))),
      h('tbody', {}, list.map(t => h('tr', { class: 'click', onclick: () => { location.hash = '#/t/' + t.slug; } },
        h('td', {}, h('strong', {}, t.clientName), h('div', { class: 'muted' }, t.deploymentName + ' · ' + t.slug)),
        h('td', {}, t.status === 'published' ? h('a', { href: t.url, target: '_blank', rel: 'noopener', onclick: e => e.stopPropagation() }, t.domain) : t.domain),
        h('td', {}, t.bc.environment ? `${t.bc.environment} · ${t.bc.companyName || '—'}` : h('span', { class: 'muted' }, 'not connected')),
        h('td', {}, t.release || '—', t.release && rel && t.release !== rel && t.status === 'published' ? h('div', {}, h('span', { class: 'chip blue' }, 'update available')) : null),
        h('td', {}, statusChip(t.status)))))));
  } catch (e) { body.replaceChildren(errBox(e)); }
}

// ── the Business Central picker (new client and settings tab) ──────────────
// Tenant + environment → companies → the chosen one is checked for Vantage Retail.
function bcPicker(initial, slug) {
  const st = { companyId: initial.bc?.companyId || '', companyName: initial.bc?.companyName || '' };
  const tenant = h('input', { type: 'text', value: initial.bc?.tenantId || '', placeholder: 'GUID or contoso.onmicrosoft.com' });
  const envIn = h('input', { type: 'text', value: initial.bc?.environment || 'Production' });
  const ownId = h('input', { type: 'text', value: initial.bc?.clientId || '', placeholder: 'empty = Total Retail default app' });
  const ownSecret = h('input', { type: 'password', placeholder: initial.clientSecretSet ? 'saved — leave empty to keep' : '' });
  const out = h('div');
  const chosen = h('div');

  function conn() {
    return { slug, tenantId: tenant.value.trim(), environment: envIn.value.trim(), clientId: ownId.value.trim(), clientSecret: ownSecret.value };
  }
  function showChosen() {
    chosen.replaceChildren(...(st.companyId ? [h('div', { class: 'preview' }, 'Company: ' + st.companyName)] : []));
  }
  async function check() {
    const res = h('div', { class: 'muted' }, 'Checking Vantage Retail in ' + st.companyName + '…');
    chosen.replaceChildren(h('div', { class: 'preview' }, 'Company: ' + st.companyName), res);
    try {
      const { stores } = await api('POST', '/bc/check', { ...conn(), companyId: st.companyId });
      res.replaceChildren(h('div', { class: 'alert ok' }, `Vantage Retail answers: ${stores.length} store(s)` +
        (stores.length ? ' — ' + stores.slice(0, 8).map(s => `${s.storeNo} ${s.name}`).join(', ') + (stores.length > 8 ? '…' : '') : '')));
    } catch (e) { res.replaceChildren(errBox(e)); }
  }
  const lookup = h('button', { class: 'btn ghost', type: 'button', onclick: async () => {
    out.replaceChildren(h('div', { class: 'muted' }, 'Signing in to Business Central…'));
    lookup.disabled = true;
    try {
      const { companies, clientId } = await api('POST', '/bc/companies', conn());
      if (!companies.length) { out.replaceChildren(h('div', { class: 'alert warn' }, 'No companies in this environment.')); return; }
      out.replaceChildren(h('div', { class: 'muted' }, `${companies.length} compan${companies.length === 1 ? 'y' : 'ies'} (app ${clientId}) — pick one:`),
        h('div', { class: 'companies' }, companies.map(c => h('label', {},
          h('input', { type: 'radio', name: 'company', checked: c.id === st.companyId, onchange: () => {
            st.companyId = c.id; st.companyName = c.displayName || c.name; check();
          } }),
          h('span', {}, h('strong', {}, c.displayName || c.name), h('div', { class: 'muted' }, c.name + ' · ' + c.id))))));
    } catch (e) { out.replaceChildren(errBox(e)); }
    finally { lookup.disabled = false; }
  } }, 'Look up companies');

  showChosen();
  const node = h('div', {},
    h('div', { class: 'row' },
      field('Microsoft Entra tenant', tenant, 'The client\'s tenant id or primary domain', true),
      field('Environment', envIn, 'Case-sensitive, e.g. Production'),
      lookup),
    h('details', { open: !!initial.bc?.clientId },
      h('summary', {}, 'Own app registration (optional)'),
      h('div', { class: 'row' }, field('Client id', ownId, null, true), field('Client secret', ownSecret, null, true)),
      h('div', { class: 'hint' }, 'Leave empty to use the Total Retail app from Settings (the client\'s admin consents to it once, and adds it in Business Central → Microsoft Entra Applications with Vantage Retail - All).')),
    out, chosen);
  return {
    node,
    values() {
      const v = { tenantId: tenant.value.trim(), environment: envIn.value.trim(), companyId: st.companyId,
        companyName: st.companyName, clientId: ownId.value.trim() };
      if (ownSecret.value) v.clientSecret = ownSecret.value;
      return v;
    },
  };
}

// ── the client's address ──────────────────────────────────────────────────
// A subdomain of the base domain, or any full name that already points at this box
// (the base domain itself, or <code>.<ip>.sslip.io while DNS cannot be changed).
function addressPicker(initial, getCode) {
  const own = !!initial.customDomain;
  const modeSub = h('input', { type: 'radio', name: 'addr', checked: !own });
  const modeFull = h('input', { type: 'radio', name: 'addr', checked: own });
  const sub = h('input', { type: 'text', value: initial.subdomain || '' });
  const full = h('input', { type: 'text', value: initial.customDomain || '', placeholder: 'e.g. ' + ME.baseDomain });
  const preview = h('div', { class: 'preview' });
  let subTouched = !!initial.subdomain;
  const sslip = () => ME.publicIp ? `${getCode() || 'client'}.${ME.publicIp.replace(/\./g, '-')}.sslip.io` : '';
  const suggest = h('div', { class: 'btns' });
  function render() {
    if (!subTouched) sub.value = getCode();
    sub.disabled = !modeSub.checked;
    full.disabled = !modeFull.checked;
    const d = modeSub.checked ? (sub.value ? `${sub.value}.${ME.baseDomain}` : '') : full.value.trim().toLowerCase();
    preview.textContent = d ? 'https://' + d : '';
    const opts = [ME.baseDomain, sslip()].filter(Boolean);
    suggest.replaceChildren(...(modeFull.checked ? opts.map(o => h('button', { type: 'button', class: 'btn ghost small',
      onclick: () => { full.value = o; render(); } }, o)) : []));
  }
  sub.addEventListener('input', () => { subTouched = true; sub.value = slugify(sub.value); render(); });
  full.addEventListener('input', render);
  modeSub.addEventListener('change', render);
  modeFull.addEventListener('change', render);
  render();
  return {
    node: h('div', {},
      h('div', { class: 'row top' },
        h('label', { class: 'f' }, h('span', {}, modeSub, ' Subdomain'), sub, h('span', { class: 'hint' }, '.' + ME.baseDomain + ' — needs DNS for that name (or *.' + ME.baseDomain + ')')),
        h('label', { class: 'f wide' }, h('span', {}, modeFull, ' Full address'), full,
          h('span', { class: 'hint' }, 'A name that already points at this box' + (ME.publicIp ? ` (${ME.publicIp})` : '') + '. sslip.io names need no DNS: good until DNS can be set.'))),
      suggest, preview),
    refresh: render,
    values: () => modeSub.checked ? { subdomain: sub.value, customDomain: '' } : { subdomain: sub.value || getCode(), customDomain: full.value.trim() },
  };
}

// ── new client ─────────────────────────────────────────────────────────────
function newClientView() {
  const name = h('input', { type: 'text' });
  const code = h('input', { type: 'text' });
  const dep = h('input', { type: 'text' });
  const addr = addressPicker({}, () => code.value);
  let codeTouched = false, depTouched = false;
  const sync = () => {
    if (!codeTouched) code.value = slugify(name.value);
    if (!depTouched) dep.value = name.value;
    addr.refresh();
  };
  name.addEventListener('input', sync);
  code.addEventListener('input', () => { codeTouched = true; code.value = slugify(code.value); sync(); });
  dep.addEventListener('input', () => { depTouched = true; });
  const bc = bcPicker({}, '');
  const msg = h('div');

  async function save(andPublish) {
    msg.replaceChildren();
    try {
      const { tenant } = await api('POST', '/tenants', {
        slug: code.value, clientName: name.value, deploymentName: dep.value, ...addr.values(), ...bc.values(),
      });
      if (andPublish) {
        const { jobId } = await api('POST', `/tenants/${tenant.slug}/publish`);
        sessionStorage.setItem('job:' + tenant.slug, jobId);
      }
      location.hash = '#/t/' + tenant.slug;
    } catch (e) { msg.replaceChildren(errBox(e)); window.scrollTo(0, document.body.scrollHeight); }
  }

  mount(shell('new',
    h('h1', {}, 'New client'), h('p', { class: 'sub' }, 'A client gets its own StockCount server, database and portal.'),
    h('div', { class: 'card' }, h('h2', {}, '1. Client'),
      h('div', { class: 'row' },
        field('Client name', name, 'e.g. Maflam Trading', true),
        field('Code', code, 'Short and permanent: names the stack (sc-<code>)')),
      h('div', { class: 'row' }, field('Deployment name', dep, 'Shown in the app\'s server setup and the portal', true))),
    h('div', { class: 'card' }, h('h2', {}, '2. Address'), addr.node),
    h('div', { class: 'card' }, h('h2', {}, '3. Business Central (Vantage Retail)'), bc.node),
    msg,
    h('div', { class: 'btns' },
      h('button', { class: 'btn', onclick: () => save(true) }, 'Save and publish'),
      h('button', { class: 'btn ghost', onclick: () => save(false) }, 'Save as draft'))));
  name.focus();
}

// ── one client ─────────────────────────────────────────────────────────────
async function clientView(slug, tab) {
  let data;
  try { data = await api('GET', '/tenants/' + slug); }
  catch (e) { mount(shell('clients', errBox(e))); return; }
  const t = data.tenant;
  const tabs = ['overview', 'settings', 'logs'];
  const head = h('div', { class: 'row' },
    h('div', { class: 'grow' },
      h('h1', {}, t.clientName, ' ', statusChip(t.status)),
      h('p', { class: 'sub' }, t.status === 'published' ? h('a', { href: t.url, target: '_blank', rel: 'noopener' }, t.url) : t.url,
        ` · ${t.deploymentName} · sc-${t.slug}`)),
    h('div', { class: 'btns' },
      h('button', { class: 'btn', disabled: data.busy, onclick: () => publish(slug) },
        t.status === 'draft' || t.status === 'removed' ? 'Publish' : (t.release && t.release !== ME.currentRelease ? 'Update to ' + ME.currentRelease : 'Publish again'))));
  const nav = h('div', { class: 'tabs' }, tabs.map(k => h('a', { href: `#/t/${slug}/${k}`, class: k === tab ? 'on' : '' }, k[0].toUpperCase() + k.slice(1))));
  const content = h('div');
  mount(shell('clients', head, nav, h('div', { id: 'job' }), content));

  const pending = sessionStorage.getItem('job:' + slug);
  if (pending) { sessionStorage.removeItem('job:' + slug); showJob(pending, 'Publishing ' + t.clientName, () => clientView(slug, tab)); }
  else if (data.busy && data.lastJob) showJob(data.lastJob.id, 'Running', () => clientView(slug, tab));

  if (tab === 'settings') return content.replaceChildren(settingsTab(t));
  if (tab === 'logs') return content.replaceChildren(logsTab(slug));
  content.replaceChildren(overviewTab(t, data));
}

async function publish(slug) {
  try {
    const { jobId } = await api('POST', `/tenants/${slug}/publish`);
    showJob(jobId, 'Publishing', () => route());
  } catch (e) { const j = document.getElementById('job'); j && j.replaceChildren(errBox(e)); }
}

function overviewTab(t, data) {
  const services = h('div', { class: 'muted' }, t.status === 'draft' ? 'Not published yet.' : 'Loading…');
  if (t.status !== 'draft') {
    api('GET', `/tenants/${t.slug}/status`).then(({ services: s }) => {
      if (!s.length) { services.replaceChildren(h('span', { class: 'muted' }, 'No containers.')); return; }
      services.replaceChildren(h('table', {}, h('thead', {}, h('tr', {}, ['Service', 'State', 'Health', 'Status'].map(x => h('th', {}, x)))),
        h('tbody', {}, s.map(r => h('tr', {}, h('td', {}, r.service),
          h('td', {}, h('span', { class: 'chip ' + (r.state === 'running' ? 'green' : 'red') }, r.state)),
          h('td', {}, r.health ? h('span', { class: 'chip ' + (r.health === 'healthy' ? 'green' : 'amber') }, r.health) : '—'),
          h('td', { class: 'muted' }, r.status))))));
    }).catch(e => services.replaceChildren(errBox(e)));
  }
  const pwOut = h('div');
  const action = (label, fn, cls) => h('button', { class: 'btn ghost small ' + (cls || ''), disabled: data.busy, onclick: fn }, label);
  const act = async (path, body, msg) => {
    try { await api('POST', `/tenants/${t.slug}/${path}`, body); if (msg) alert(msg); route(); }
    catch (e) { alert(e.message); }
  };
  return h('div', {},
    h('div', { class: 'card' }, h('h2', {}, 'Deployment'),
      h('div', { class: 'kv' },
        h('div', {}, 'Address'), h('div', {}, t.url),
        h('div', {}, 'Release'), h('div', {}, t.release || '—', ME.currentRelease && t.release && t.release !== ME.currentRelease ? ` (current: ${ME.currentRelease})` : ''),
        h('div', {}, 'Published'), h('div', {}, when(t.publishedAt)),
        h('div', {}, 'Business Central'), h('div', {}, `${t.bc.tenantId || '—'} / ${t.bc.environment || '—'}`),
        h('div', {}, 'Company'), h('div', {}, t.bc.companyName || '—'),
        h('div', {}, 'App registration'), h('div', {}, t.usesDefaultApp ? 'Total Retail default' : t.bc.clientId),
        h('div', {}, 'Portal admin'), h('div', {}, t.adminPasswordSetAt ? 'admin — password set ' + when(t.adminPasswordSetAt) : 'admin — set at first publish'))),
    h('div', { class: 'card' }, h('div', { class: 'row' }, h('h2', { class: 'grow' }, 'Containers'),
      action('Refresh', () => route())), services),
    t.status !== 'draft' ? h('div', { class: 'card' }, h('h2', {}, 'Actions'),
      h('div', { class: 'btns' },
        t.status === 'published' ? action('Stop', () => confirm('Stop ' + t.clientName + '? The app and portal go offline; data is kept.') && act('stop')) : null,
        t.status === 'stopped' ? action('Start', () => act('start')) : null,
        t.status === 'published' ? action('New portal admin password', async () => {
          if (!confirm('Replace the portal admin password? The old one stops working.')) return;
          try { const r = await api('POST', `/tenants/${t.slug}/admin-password`); pwOut.replaceChildren(passwordBox(r.password)); }
          catch (e) { pwOut.replaceChildren(errBox(e)); }
        }) : null,
        t.status !== 'removed' ? action('Take down', () => {
          const c = prompt(`Take ${t.clientName} down? Containers are removed; the database is KEPT and Publish brings it back.\n\nType the code "${t.slug}" to confirm:`);
          if (c === t.slug) act('remove', { confirm: c, deleteData: false });
        }) : null,
        action('Delete client and data…', () => {
          const c = prompt(`DELETE ${t.clientName} and its database? This cannot be undone.\n\nType the code "${t.slug}" to confirm:`);
          if (c === t.slug) api('POST', `/tenants/${t.slug}/remove`, { confirm: c, deleteData: true })
            .then(() => { location.hash = '#/'; }).catch(e => alert(e.message));
        }, 'danger')),
      pwOut) : null);
}

function passwordBox(pw) {
  return h('div', { class: 'alert ok' }, 'Portal sign-in: user ', h('strong', {}, 'admin'), ', password', h('br'),
    h('span', { class: 'secret' }, pw), h('br'),
    'Shown only now. Give it to the client\'s administrator; they should change it after signing in.');
}

function settingsTab(t) {
  const bc = bcPicker(t, t.slug);
  const dep = h('input', { type: 'text', value: t.deploymentName });
  const name = h('input', { type: 'text', value: t.clientName });
  const addr = addressPicker(t, () => t.slug);
  const smsUrl = h('input', { type: 'text', value: t.smsBaseUrl || '', placeholder: 'console default' });
  const smsSender = h('input', { type: 'text', value: t.smsSender || '', placeholder: 'console default' });
  const smsKey = h('input', { type: 'password', placeholder: t.smsApiKeySet ? 'saved — leave empty to keep' : 'console default' });
  const tuning = {};
  const tuneRow = h('div', { class: 'row' }, ME.tuningKeys.map(k => {
    tuning[k] = h('input', { type: 'text', value: (t.tuning || {})[k] || '', placeholder: 'default' });
    return field(k, tuning[k]);
  }));
  const msg = h('div');
  return h('div', {},
    h('div', { class: 'card' }, h('h2', {}, 'Client'),
      h('div', { class: 'row' }, field('Client name', name, null, true), field('Deployment name', dep, null, true))),
    h('div', { class: 'card' }, h('h2', {}, 'Address'), addr.node,
      h('div', { class: 'hint' }, 'A change moves the site at the next publish; devices then need the new server address.')),
    h('div', { class: 'card' }, h('h2', {}, 'Business Central'), bc.node),
    h('div', { class: 'card' }, h('h2', {}, 'SMS (OTP) — empty uses the console default'),
      h('div', { class: 'row' }, field('Base URL', smsUrl, null, true), field('Sender', smsSender), field('API key', smsKey))),
    h('details', { class: 'card' }, h('summary', {}, 'Server tuning'), tuneRow),
    msg,
    h('div', { class: 'btns' }, h('button', { class: 'btn', onclick: async () => {
      msg.replaceChildren();
      const body = { clientName: name.value, deploymentName: dep.value, ...addr.values(), ...bc.values(),
        smsBaseUrl: smsUrl.value, smsSender: smsSender.value, tuning: Object.fromEntries(Object.entries(tuning).map(([k, i]) => [k, i.value])) };
      if (smsKey.value) body.smsApiKey = smsKey.value;
      try {
        await api('PUT', '/tenants/' + t.slug, body);
        msg.replaceChildren(h('div', { class: 'alert ok' }, t.status === 'draft' ? 'Saved.' : 'Saved. Publish again to apply the changes to the running server.'));
      } catch (e) { msg.replaceChildren(errBox(e)); }
    } }, 'Save')));
}

function logsTab(slug) {
  const svc = h('select', {}, ['stocktake-api', 'stocktake-web', 'stocktake-proxy', 'stocktake-db', 'stocktake-cache'].map(s => h('option', { value: s }, s)));
  const out = h('pre', { class: 'log' }, 'Pick a service.');
  const load = async () => {
    out.textContent = 'Loading…';
    try { out.textContent = (await api('GET', `/tenants/${slug}/logs?service=${svc.value}`)).logs || '(empty)'; out.scrollTop = out.scrollHeight; }
    catch (e) { out.textContent = e.message; }
  };
  svc.addEventListener('change', load);
  load();
  return h('div', { class: 'card' }, h('div', { class: 'row' }, field('Service', svc), h('button', { class: 'btn ghost', onclick: load }, 'Refresh')), out);
}

// ── jobs (publish / update all) ────────────────────────────────────────────
function showJob(id, title, onDone) {
  const box = document.getElementById('job');
  if (!box) return;
  const status = h('span', { class: 'chip blue' }, 'running');
  const log = h('pre', { class: 'log' });
  const extra = h('div');
  box.replaceChildren(h('div', { class: 'card' }, h('div', { class: 'row' }, h('h2', { class: 'grow' }, title), status), extra, log));
  let stop = false;
  const tick = async () => {
    if (stop || !document.body.contains(box)) return;
    try {
      const j = await api('GET', '/jobs/' + id);
      log.textContent = j.lines.join('\n');
      log.scrollTop = log.scrollHeight;
      if (j.status !== 'running') {
        stop = true;
        const cls = { ok: 'green', warning: 'amber', failed: 'red' }[j.status];
        status.className = 'chip ' + cls;
        status.textContent = { ok: 'done', warning: 'done, with a warning', failed: 'failed' }[j.status];
        if (j.result && j.result.adminPassword) extra.replaceChildren(passwordBox(j.result.adminPassword));
        if (j.result && j.result.url && j.status !== 'failed') extra.append(h('p', {}, 'Open ', h('a', { href: j.result.url, target: '_blank', rel: 'noopener' }, j.result.url)));
        if (onDone) extra.append(h('button', { class: 'btn ghost small', onclick: onDone }, 'Refresh page'));
        return;
      }
    } catch (e) { log.textContent += '\n' + e.message; }
    setTimeout(tick, 1500);
  };
  tick();
}

// ── console settings ───────────────────────────────────────────────────────
async function settingsView() {
  const body = h('div', {}, 'Loading…');
  mount(shell('settings', h('h1', {}, 'Settings'), h('p', { class: 'sub' }, 'Defaults for every client.'), body));
  let s;
  try { s = await api('GET', '/settings'); } catch (e) { body.replaceChildren(errBox(e)); return; }
  const cid = h('input', { type: 'text', value: s.defaultClientId });
  const csec = h('input', { type: 'password', placeholder: s.defaultClientSecretSet ? 'saved — leave empty to keep' : '' });
  const smsUrl = h('input', { type: 'text', value: s.smsBaseUrl });
  const smsSender = h('input', { type: 'text', value: s.smsSender });
  const smsKey = h('input', { type: 'password', placeholder: s.smsApiKeySet ? 'saved — leave empty to keep' : '' });
  const consentTenant = h('input', { type: 'text', placeholder: 'client tenant id or domain' });
  const consentLink = h('div', { class: 'preview' });
  const updateLink = () => {
    const t = consentTenant.value.trim(), c = cid.value.trim();
    consentLink.replaceChildren(t && c ? h('a', { href: `https://login.microsoftonline.com/${encodeURIComponent(t)}/adminconsent?client_id=${encodeURIComponent(c)}`, target: '_blank', rel: 'noopener' },
      `https://login.microsoftonline.com/${t}/adminconsent?client_id=${c}`) : '');
  };
  consentTenant.addEventListener('input', updateLink);
  cid.addEventListener('input', updateLink);
  const msg = h('div');
  body.replaceChildren(
    h('div', { class: 'card' }, h('h2', {}, 'Total Retail app registration (default)'),
      h('div', { class: 'row' }, field('Client id', cid, null, true), field('Client secret', csec, null, true)),
      h('div', { class: 'hint' }, 'A multi-tenant app registration in Total Retail\'s Entra tenant, with the Business Central API permission API.ReadWrite.All (application). Each client\'s administrator consents to it once (link below), then adds it in Business Central → Microsoft Entra Applications, Enabled, with Vantage Retail - All and D365 BASIC.'),
      h('div', { class: 'row' }, field('Admin consent link for tenant', consentTenant, null, true)), consentLink),
    h('div', { class: 'card' }, h('h2', {}, 'SMS (OTP) defaults'),
      h('div', { class: 'row' }, field('Base URL', smsUrl, null, true), field('Sender', smsSender), field('API key', smsKey))),
    h('div', { class: 'card' }, h('h2', {}, 'This box'),
      h('div', { class: 'kv' },
        h('div', {}, 'Console'), h('div', {}, 'https://' + ME.consoleDomain),
        h('div', {}, 'Client addresses'), h('div', {}, `<subdomain>.${ME.baseDomain}, or a full name pointing here`),
        h('div', {}, 'nginx-proxy network'), h('div', {}, ME.proxyNetwork),
        h('div', {}, 'Public IP (DNS check)'), h('div', {}, ME.publicIp || 'not set — DNS is not checked against it'),
        h('div', {}, 'Current release'), h('div', {}, ME.currentRelease || 'none built yet'))),
    msg,
    h('div', { class: 'btns' }, h('button', { class: 'btn', onclick: async () => {
      msg.replaceChildren();
      const b = { defaultClientId: cid.value, smsBaseUrl: smsUrl.value, smsSender: smsSender.value };
      if (csec.value) b.defaultClientSecret = csec.value;
      if (smsKey.value) b.smsApiKey = smsKey.value;
      try { await api('PUT', '/settings', b); msg.replaceChildren(h('div', { class: 'alert ok' }, 'Saved.')); csec.value = ''; smsKey.value = ''; }
      catch (e) { msg.replaceChildren(errBox(e)); }
    } }, 'Save')));
  updateLink();
}

route();
