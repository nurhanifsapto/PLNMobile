'use strict';

const GSHEETS_SCRIPT_TEMPLATE = `function doPost(e) {
  var body = JSON.parse(e.postData.contents || '{}');
  var SECRET = ''; // Opsional: samakan dengan Secret di dashboard PLN Mobile
  if (SECRET && body.secret !== SECRET) {
    return ContentService.createTextOutput(JSON.stringify({ ok: false, error: 'Unauthorized' }))
      .setMimeType(ContentService.MimeType.JSON);
  }
  var ss = SpreadsheetApp.getActiveSpreadsheet();
  var sheet = ss.getSheetByName('Transaksi') || ss.insertSheet('Transaksi');
  var headers = [
    'No','No TRX','Ref ID','Waktu WIB','Update WIB','Sumber','Akun PLN',
    'No Meter','Nama Pelanggan','Tarif/Daya','kWh','Produk','Nominal','Biaya','Total',
    'Metode','Status','Token','VA','Error Code','Pesan','Hash PLN','Full Reply'
  ];
  if (sheet.getLastRow() === 0) {
    sheet.appendRow(headers);
  } else if (String(sheet.getRange(1, 1).getValue()) === 'No TRX') {
    sheet.insertColumnBefore(1);
    sheet.getRange(1, 1, 1, headers.length).setValues([headers]);
  } else if (sheet.getLastColumn() < headers.length) {
    sheet.getRange(1, 1, 1, headers.length).setValues([headers]);
  }
  var rows = body.rows || [];
  var existing = {};
  if (sheet.getLastRow() > 1) {
    var colB = sheet.getRange(2, 2, sheet.getLastRow() - 1, 1).getValues();
    for (var i = 0; i < colB.length; i++) {
      if (colB[i][0]) existing[String(colB[i][0])] = i + 2;
    }
  }
  rows.forEach(function(r) {
    var rowIdx = r.transactionNo ? existing[String(r.transactionNo)] : null;
    var targetRow = rowIdx || (sheet.getLastRow() + 1);
    var vals = [
      targetRow - 1,
      r.transactionNo || '', r.refId || '', r.createdWIB || '', r.updatedWIB || '',
      r.source || '', r.username || '', r.meter || '', r.customerName || '',
      r.tariffPower || '', r.kwh || '', r.productCode || '', r.amount || 0, r.fee || 0, r.total || 0,
      r.method || '', r.status || '', r.token || '', r.va || '',
      r.errorCode || '', r.message || '', r.plnHash || '', r.fullReply || ''
    ];
    if (rowIdx) {
      sheet.getRange(rowIdx, 1, 1, vals.length).setValues([vals]);
    } else {
      sheet.appendRow(vals);
      if (r.transactionNo) existing[String(r.transactionNo)] = sheet.getLastRow();
    }
  });
  return ContentService.createTextOutput(JSON.stringify({ ok: true, count: rows.length }))
    .setMimeType(ContentService.MimeType.JSON);
}`;

async function loadGoogleSheets() {
  if (!$('gsheetsForm')) return;
  const s = await api('/gsheets/settings');
  $('gsheetsURL').value = s.url || '';
  $('gsheetsEnabled').checked = !!s.enabled;
  $('gsheetsSecret').value = '';
  $('gsheetsSecret').placeholder = s.hasSecret ? 'Secret tersimpan (kosongkan jika tidak ganti)' : 'Opsional: secret verifikasi';
  const badge = $('gsheetsBadge');
  badge.textContent = s.enabled && s.url ? 'Aktif' : 'Belum aktif';
  badge.className = 'pill' + (s.enabled && s.url ? ' ready' : ' muted');
  const statusEl = $('gsheetsStatus');
  if (s.lastError) {
    statusEl.textContent = 'Terakhir gagal: ' + s.lastError;
  } else if (s.lastSync) {
    statusEl.textContent = 'Sinkron terakhir: ' + date(s.lastSync);
  } else {
    statusEl.textContent = 'Tempel Web App URL dari Google Apps Script lalu aktifkan untuk auto-sync.';
  }
  if ($('gsheetsTemplate')) $('gsheetsTemplate').textContent = GSHEETS_SCRIPT_TEMPLATE;
}

async function loadProductCatalog() {
  if (!$('productCatalogList')) return;
  const data = await api('/products');
  const prepaid = (data.products || []).find(p => p.code === 'PLN_PREPAID');
  const denoms = prepaid?.denominations || [];
  const rows = denoms.map(d => `
    <div class="product-row">
      <span><strong><code>${esc(d.code)}</code></strong><small>Token PLN Prabayar</small></span>
      <span class="amount"><b>${esc(money(d.amount))}</b></span>
      <span><span class="pill ready">Prabayar · Order</span></span>
      <span class="right"><button type="button" class="ghost small" data-copy-code="${esc(d.code)}">Salin kode</button></span>
    </div>
  `);
  rows.push(`
    <div class="product-row">
      <span><strong><code>PLN_POSTPAID</code></strong><small>Cek tagihan PLN Pascabayar</small></span>
      <span class="amount"><b>Sesuai tagihan</b></span>
      <span><span class="pill">Pascabayar · Cek</span></span>
      <span class="right"><button type="button" class="ghost small" data-copy-code="PLN_POSTPAID">Salin kode</button></span>
    </div>
  `);
  $('productCatalogList').innerHTML = rows.join('');
}

if ($('gsheetsForm')) {
  $('gsheetsForm').onsubmit = e => {
    e.preventDefault();
    run($('saveGsheets'), async () => {
      await api('/gsheets/settings', {
        url: $('gsheetsURL').value.trim(),
        secret: $('gsheetsSecret').value.trim(),
        enabled: $('gsheetsEnabled').checked
      });
      await loadGoogleSheets();
      toast('Pengaturan Google Sheets disimpan');
    });
  };
}
if ($('testGsheets')) {
  $('testGsheets').onclick = () => run($('testGsheets'), async () => {
    await api('/gsheets/test', {});
    await loadGoogleSheets();
    toast('Baris tes berhasil dikirim ke Google Sheets');
  });
}
if ($('syncAllGsheets')) {
  $('syncAllGsheets').onclick = () => run($('syncAllGsheets'), async () => {
    const res = await api('/gsheets/sync-all', {});
    await loadGoogleSheets();
    toast(`Sinkron selesai: ${res.synced || 0} transaksi dikirim ke Google Sheets`);
  });
}
if ($('copyGsheetsTemplate')) {
  $('copyGsheetsTemplate').onclick = () => run($('copyGsheetsTemplate'), async () => {
    await navigator.clipboard.writeText(GSHEETS_SCRIPT_TEMPLATE);
    toast('Script Code.gs disalin');
  });
}
if ($('productCatalogList')) {
  $('productCatalogList').onclick = e => {
    const btn = e.target.closest('[data-copy-code]');
    if (!btn) return;
    run(btn, async () => {
      await navigator.clipboard.writeText(btn.dataset.copyCode);
      toast('Kode ' + btn.dataset.copyCode + ' disalin');
    });
  };
}
