'use strict';
const byId = id => document.getElementById(id);
const escapeHTML = value => String(value ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const formatTime = value => new Date(value).toLocaleString('id-ID', { dateStyle: 'short', timeStyle: 'medium' });
const formatMoney = value => new Intl.NumberFormat('id-ID', { style: 'currency', currency: 'IDR', maximumFractionDigits: 0 }).format(value || 0);

let filter = new URLSearchParams(location.search).get('order') || '';
let lastReport = null;
let loading = false;
let evFilter = 'all';
let evPage = 0;
const PAGE_SIZE = 20;

byId('orderFilter').value = filter;
const eventNames = {
  order_received: 'Order masuk',
  order_state: 'Status berubah',
  pay_requested: 'Pembayaran diminta',
  auto_pay_started: 'Auto-bayar dimulai',
  auto_pay_skipped: 'Auto-bayar dilewati',
  h2h_repeated: 'Ref order berulang',
  request_auth: 'Status sesi',
  http_start: 'Request dikirim',
  http_end: 'Respons upstream',
  push_order_identity: 'Mapping customer ID',
  server_started: 'Diagnostik aktif'
};

function filteredEvents() {
  const all = (lastReport?.events || []).slice().reverse();
  if (evFilter === 'error') return all.filter(e => e.error || e.errorCode || (e.httpStatus && e.httpStatus >= 400) || e.paymentTarget === 'pln_failed');
  if (evFilter === 'http') return all.filter(e => e.event === 'http_start' || e.event === 'http_end');
  if (evFilter === 'order') return all.filter(e => e.event !== 'http_start' && e.event !== 'http_end' && e.event !== 'request_auth');
  return all;
}

function renderEvents() {
  const items = filteredEvents();
  const totalPages = Math.max(1, Math.ceil(items.length / PAGE_SIZE));
  if (evPage >= totalPages) evPage = totalPages - 1;
  if (evPage < 0) evPage = 0;
  const slice = items.slice(evPage * PAGE_SIZE, (evPage + 1) * PAGE_SIZE);

  byId('diagEventCount').textContent = `${items.length} log`;
  byId('diagPageInfo').textContent = `Hal ${evPage + 1} / ${totalPages}`;
  byId('diagPrev').disabled = evPage === 0;
  byId('diagNext').disabled = evPage >= totalPages - 1;

  const expanded = new Set([...document.querySelectorAll('[data-event-key][open]')].map(el => el.dataset.eventKey));
  byId('diagnosticEvents').innerHTML = slice.map(event => {
    const key = [event.at, event.attemptId, event.event, event.endpoint].join(':');
    const isErr = !!(event.error || event.errorCode || (event.httpStatus && event.httpStatus >= 400));
    const httpBadge = event.httpStatus ? `<span class="pill ${event.httpStatus >= 400 ? 'failed' : 'ready'}">HTTP ${Number(event.httpStatus)}</span>` : '';
    const dur = event.durationMs !== undefined ? `<small style="display:inline;margin:0">${Number(event.durationMs)} ms</small>` : '';
    const trxNo = event.transactionNo || '';
    const trxBadge = trxNo
      ? `<a class="pill muted" href="/?tab=history&order=${encodeURIComponent(trxNo)}" title="Buka di Riwayat transaksi">${escapeHTML(trxNo)}</a>`
      : `<span class="pill muted">Server</span>`;
    return `<details class="diagnostic-event ${isErr ? 'is-error' : ''}" data-event-key="${escapeHTML(key)}" ${expanded.has(key) ? 'open' : ''}><summary><small style="display:inline;margin:0">${escapeHTML(formatTime(event.at))}</small>${trxBadge}<strong>${escapeHTML(eventNames[event.event] || event.event)}</strong><span>${escapeHTML(event.endpoint || event.stage || '')}</span>${httpBadge}${dur}</summary><pre>${escapeHTML(JSON.stringify(event, null, 2))}</pre></details>`;
  }).join('') || '<p class="hint">Belum ada log yang cocok dengan filter ini.</p>';
}

async function refreshDiagnostics() {
  if (loading || document.hidden) return;
  loading = true;
  try {
    const response = await fetch('/api/diagnostics' + (filter ? '?order=' + encodeURIComponent(filter) : ''), { credentials: 'same-origin', cache: 'no-store' });
    if (response.status === 401) throw new Error('Sesi dashboard belum aktif. Buka Dashboard dan login, lalu kembali ke halaman ini.');
    const report = await response.json();
    if (!response.ok) throw new Error(report.error || 'Diagnostik belum dapat dibaca.');
    lastReport = report;
    byId('diagnosticStatus').textContent = `Diperiksa ${formatTime(report.checkedAt)} · Auto-bayar H2H ${report.autoPayEnabled ? 'aktif' : 'mati'} · Batas ${formatMoney(report.maxTotal)}`;
    byId('diagnosticError').hidden = !report.diagnosticError;
    byId('diagnosticError').textContent = report.diagnosticError || '';
    byId('diagOrderCount').textContent = `${(report.orders || []).length} order`;
    byId('diagnosticOrders').innerHTML = (report.orders || []).map(o => `<tr><td><a href="/diagnostics.html?order=${encodeURIComponent(o.id)}">${escapeHTML(o.transactionNo)}</a><small>${escapeHTML(formatTime(o.created))} · ${o.attemptCount} percobaan · <a href="/?tab=history&order=${encodeURIComponent(o.id)}">Buka di Riwayat →</a></small></td><td>${escapeHTML(o.source)}<small>${escapeHTML(o.method)}</small></td><td>${escapeHTML(formatMoney(o.total))}</td><td><span class="pill ${escapeHTML(o.status)}">${escapeHTML(o.status)}</span><small>${escapeHTML(o.stage || '—')} ${o.errorCode ? '· ' + escapeHTML(o.errorCode) : ''}</small></td><td>${o.autoPayAttempted ? 'Sudah dicoba' : o.autoPayOnCreate ? 'Aktif' : 'Manual'}<small>${escapeHTML(o.paymentTarget)}</small></td></tr>`).join('') || '<tr><td colspan="5"><span class="hint">Belum ada order tersimpan di vault ini.</span></td></tr>';
    renderEvents();
  } catch (error) {
    byId('diagnosticError').hidden = false;
    byId('diagnosticError').textContent = error.message;
  } finally {
    loading = false;
  }
}

byId('applyFilter').onclick = () => {
  filter = byId('orderFilter').value.trim();
  evPage = 0;
  history.replaceState(null, '', '/diagnostics.html' + (filter ? '?order=' + encodeURIComponent(filter) : ''));
  refreshDiagnostics();
};
byId('clearFilter').onclick = () => {
  byId('orderFilter').value = '';
  byId('applyFilter').click();
};
byId('orderFilter').addEventListener('keydown', e => {
  if (e.key === 'Enter') byId('applyFilter').click();
});
byId('diagEventFilterPills').onclick = e => {
  const btn = e.target.closest('[data-ev-filter]');
  if (!btn) return;
  evFilter = btn.dataset.evFilter;
  evPage = 0;
  byId('diagEventFilterPills').querySelectorAll('[data-ev-filter]').forEach(b => b.classList.toggle('active', b === btn));
  renderEvents();
};
byId('diagPrev').onclick = () => { if (evPage > 0) { evPage--; renderEvents(); byId('diagnosticEvents').scrollTop = 0; } };
byId('diagNext').onclick = () => { evPage++; renderEvents(); byId('diagnosticEvents').scrollTop = 0; };
byId('copyDiagnostics').onclick = async () => {
  if (!lastReport) return;
  try {
    await navigator.clipboard.writeText(JSON.stringify(lastReport, null, 2));
    byId('diagnosticStatus').textContent = 'Diagnostik tersalin ke clipboard.';
  } catch {
    byId('diagnosticError').hidden = false;
    byId('diagnosticError').textContent = 'Browser tidak mengizinkan menyalin diagnostik.';
  }
};
document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshDiagnostics(); });
refreshDiagnostics();
setInterval(refreshDiagnostics, 5000);
