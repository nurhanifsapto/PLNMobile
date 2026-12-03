'use strict';

const paymentNames = {
  ALLOWALLET: 'Allo Wallet', ALLOPAYLATER: 'Allo PayLater · 1 bulan', MOTIONPAY: 'MotionPay', BILPAY: 'BilPay',
  CIMB: 'CIMB Doku', CIMB_TF: 'CIMB Transfer', NAGARI: 'Nagari'
};

function receiptData(order) {
  const receipt = order.receipt || {};
  const items = new Map();
  const extras = [];
  for (const group of Array.isArray(receipt.informations) ? receipt.informations : []) {
    for (const item of Array.isArray(group?.data) ? group.data : []) {
      if (!item || typeof item !== 'object') continue;
      const code = String(item.code || '').toLowerCase();
      if (code && item.value !== null && item.value !== undefined && item.value !== '') {
        items.set(code, item.value);
      }
      if (code === 'tagline' && item.value) extras.push({ label: 'Informasi PLN', value: item.value });
    }
  }
  const value = (...keys) => {
    for (const key of keys) {
      const direct = receipt[key];
      if (direct !== null && direct !== undefined && direct !== '' && typeof direct !== 'object') return direct;
      const nested = items.get(key.toLowerCase());
      if (nested !== null && nested !== undefined && nested !== '') return nested;
    }
    return null;
  };
  return { value, extras };
}

function receiptJSON(order) {
  return {
    id: order.id,
    transactionNo: order.transactionNo ?? null,
    refId: order.refId ?? null,
    status: order.status,
	canRetry: order.canRetry ?? false,
	attemptId: order.attemptId ?? null,
	attempts: order.attempts ?? [],
    message: order.message ?? null,
    paymentStage: order.paymentStage ?? null,
	closedAt: order.closedAt ?? null,
	closedFromStatus: order.closedFromStatus ?? null,
    username: order.username,
    meter: order.meter,
    productCode: 'PLN_' + order.amount,
    amount: order.amount,
    fee: order.fee,
    total: order.total,
    method: order.method,
    payLater: order.payLater ?? null,
    alloOtp: order.alloOtp ?? null,
    created: order.created,
    updated: order.updated,
    meterData: order.meterData ?? null,
    receipt: order.receipt ?? null,
    postPurchaseQuota: order.postPurchaseQuota ?? null
  };
}

function detailRow(label, value, emphasis = false) {
  if (value === null || value === undefined || value === '') return '';
  return `<div class="detail-row${emphasis ? ' emphasis' : ''}"><dt>${esc(label)}</dt><dd>${esc(value)}</dd></div>`;
}

function detailSection(title, rows) {
  const content = rows.filter(Boolean).join('');
  return content ? `<section class="detail-section"><h3>${esc(title)}</h3><dl>${content}</dl></section>` : '';
}

function receiptCurrency(value, fallback = 0) {
  if (typeof value === 'number') return money(value);
  const digits = String(value ?? '').replace(/[^\d]/g, '');
  return money(digits ? Number(digits) : fallback);
}

function renderReceipt(order) {
  const { value, extras } = receiptData(order);
  const token = value('token');
  const customer = value('consumer_name', 'name') || order.meterData?.name;
  const meterNo = value('meter_no') || order.meterData?.meter_no;
  const receiptTime = value('created_at') || date(order.created);
  const feeValue = value('tax');
  const fee = feeValue === null ? order.fee : feeValue;
  const total = value('total');
  const method = value('payment_gateway') || paymentNames[order.method] || order.method;

  let html = `<div class="receipt-sheet"><div class="detail-hero">${badge(order.status==='pending'&&order.canRetry?'pending_retry':order.status)}<strong>${esc(receiptCurrency(total, order.total || order.amount))}</strong><span>${esc(receiptTime)}</span></div>`;
  if (token) html += `<div class="token-box"><span class="token-label">TOKEN LISTRIK</span><div class="token-number">${esc(token)}</div><button class="secondary small" id="copyToken">Salin token</button></div>`;
  if (order.status === 'success') html += '<button type="button" class="ghost small invoice-button" id="downloadOrderInvoice">Unduh faktur PDF dari PLN</button>';
  if (order.va && order.status==='awaiting_payment') html += `<div class="token-box"><span class="token-label">VIRTUAL ACCOUNT · ${esc(paymentNames[order.method]||order.method)}</span><div class="token-number">${esc(order.va)}</div><button class="secondary small" id="copyVA">Salin virtual account</button><p class="hint">Cocokkan nomor, nama penerima dan total dengan instruksi resmi penyedia sebelum transfer.</p></div>`;
  if (order.payLater) html += detailSection('Allo PayLater · 1 bulan', [detailRow('Total pelunasan', money(order.payLater.repaymentAmount)), detailRow('Jatuh tempo', order.payLater.payDueDate), detailRow('Biaya admin', order.payLater.adminFee == null ? null : money(order.payLater.adminFee)), detailRow('Biaya layanan PayLater', order.payLater.serviceFee == null ? null : money(order.payLater.serviceFee))]);
  if (order.message && order.status !== 'success') html += `<p class="notice">${esc(order.message)}</p>`;
	if (order.attempts?.length > 1) html += `<details><summary>Riwayat percobaan (${order.attempts.length})</summary>${order.attempts.map(a=>`<p><b>Percobaan ${esc(a.number)} · ${esc(labels[a.status]||a.status)}</b><br>${esc(date(a.created))}<br>${esc(a.message||'')}</p>`).join('')}</details>`;
  if (order.status === 'success' && order.postPurchaseQuota) html += '<h3>Setelah pembelian</h3>' + quotaView(order.postPurchaseQuota);
	if (order.closedAt) html += `<p class="notice">Catatan ditutup manual pada ${esc(date(order.closedAt))} setelah saldo dan riwayat diperiksa. Penutupan ini tidak membatalkan pembayaran di PLN/Allo.</p>`;
	if (canCloseUnpaid(order)) html += `<details id="resolveOrder" class="resolve-order"><summary>Transaksi tidak terbayar? Selesaikan di sini</summary><p>Cek status dan riwayat PLN/Allo terlebih dahulu. Jika saldo tidak terpotong, tutup catatan ini agar bisa membuat penawaran baru. Riwayat tetap tersimpan. Tindakan ini tidak membatalkan pembayaran di penyedia.</p><label class="review-confirm"><input type="checkbox" id="confirmUnpaid"> <span>Saya sudah memeriksa saldo dan riwayat: saldo tidak terpotong dan transaksi ini tidak terbayar.</span></label><button type="button" class="secondary small" id="closeUnpaid" disabled>Tutup catatan transaksi</button></details>`;

  html += detailSection('Pelanggan & meter', [
    detailRow('Nama pelanggan', customer),
    detailRow('ID pelanggan', value('meter_id') || order.meter),
    detailRow('Nomor meter', meterNo),
    detailRow('Jenis layanan', value('service_type') || (order.meterData?.type === 'prepaid' ? 'Prabayar' : null)),
    detailRow('Status subsidi', order.meterData?.is_subsidized === true ? 'Bersubsidi' : order.meterData?.is_subsidized === false ? 'Non subsidi' : null),
    detailRow('Tarif / daya', value('energy') || [order.meterData?.energy_type, order.meterData?.energy ? `${order.meterData.energy} VA` : ''].filter(Boolean).join(' / ')),
    detailRow('Energi diperoleh', value('kwh') ? `${value('kwh')} kWh` : null)
  ]);
  html += detailSection('Pembayaran', [
    detailRow('Metode', method),
    detailRow('Nominal token', receiptCurrency(value('amount'), order.amount)),
    detailRow('Biaya layanan', receiptCurrency(fee, order.fee)),
    value('discount') !== null ? detailRow('Voucher & diskon', receiptCurrency(value('discount'))) : '',
    detailRow('Total pembayaran', receiptCurrency(total, order.total || order.amount), true),
    detailRow('Virtual account', value('va') || order.va)
  ]);
  html += detailSection('Transaksi', [
    detailRow('Status PLN', value('status')),
    detailRow('Tanggal', receiptTime),
    detailRow('Nomor transaksi', order.transactionNo),
    detailRow('Kode produk', 'PLN_' + order.amount),
    detailRow('Ref ID web', order.refId),
    detailRow('ID sistem', order.id),
    detailRow('Akun PLN', order.username)
  ]);
  html += detailSection('Informasi lainnya', extras.map(item => detailRow(item.label, item.value)));
  if (!token && order.status === 'success') html += '<p class="notice">Nomor token belum ditemukan di data struk ini. Periksa riwayat PLN sebelum melakukan pembelian lagi.</p>';
  if (order.status === 'awaiting_payment' && order.paymentUrl) {
    try {
      const link = new URL(order.paymentUrl);
      if (link.protocol === 'https:') {
        html += `<a class="payment-link" target="_blank" rel="noopener noreferrer" href="${esc(link.href)}">Buka halaman pembayaran ↗</a>`;
      }
    } catch {}
  }
  return html + '</div>';
}
