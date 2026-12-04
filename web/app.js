'use strict';
const $=id=>document.getElementById(id), esc=v=>String(v??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const money=n=>new Intl.NumberFormat('id-ID',{style:'currency',currency:'IDR',maximumFractionDigits:0}).format(Number(n)||0), date=n=>n?new Date(n).toLocaleString('id-ID',{dateStyle:'medium',timeStyle:'short'}):'—';
const kwhNumber=v=>{const n=Number(String(v??'').replace(',','.'));return Number.isFinite(n)&&n>0?n:null},kwhText=v=>{const n=kwhNumber(v);return n===null?null:new Intl.NumberFormat('id-ID',{maximumFractionDigits:2}).format(n)+' kWh'},subsidyText=m=>m?.is_subsidized===true?'Bersubsidi':m?.is_subsidized===false?'Non subsidi':'Status subsidi belum tersedia';
let csrf='',accounts=[],orders=[],busy=false,currentOrder=null,toastTimer,requestID='',requestFingerprint='',checkedMeterData=null,historyStatusFilter='all',ordersPage=0;const ORDERS_PAGE_SIZE=15;
const labels={awaiting_otp:'Menunggu OTP Allo',pending_retry:'Pending · order ulang',failed:'Gagal',payment_setup_failed:'Gagal sebelum debit',success:'Berhasil',quoted:'Siap dibayar',preparing:'Menyiapkan',processing:'Memproses',pending:'Menunggu token',unknown:'Perlu dicek',closed:'Ditutup manual',prepare_failed:'Cek gagal',awaiting_payment:'Menunggu pembayaran',imported:'Riwayat lama',ready:'Sesi aktif',needs_login:'Perlu login',refresh_error:'Refresh tertunda'};
const fieldNames={meter_id:'ID pelanggan',meter_no:'Nomor meter',number:'Nomor pelanggan',name:'Nama pelanggan',consumer_name:'Nama pelanggan',energy_type:'Tarif',energy:'Daya',type:'Jenis meter',address:'Alamat',phone:'Telepon',email:'Email',namaup:'Unit layanan',fasa:'Fasa',is_subsidized:'Subsidi',nama_prov:'Provinsi',nama_kab:'Kota / kabupaten',nama_kec:'Kecamatan',nama_kel:'Kelurahan',meter_kwh_number:'Nomor meter kWh',nik:'NIK',npwp:'NPWP',npwp_name:'Nama NPWP',npwp_address:'Alamat NPWP',tahun_produksi:'Tahun produksi',kwh:'kWh',payment_gateway:'Pembayaran',created_at:'Waktu pembelian',tax:'Pajak',discount:'Diskon',total:'Total',amount:'Nominal',va:'Virtual account'};
function toast(message){const el=$('toast');el.textContent=message;el.hidden=false;if(typeof el.showPopover==='function'){try{if(!el.matches(':popover-open'))el.showPopover()}catch{}}clearTimeout(toastTimer);toastTimer=setTimeout(hideToast,6500)}
function hideToast(){const el=$('toast');if(typeof el.hidePopover==='function'){try{el.hidePopover()}catch{}}el.hidden=true}
function confirmModal(title,message,okLabel='Hapus',danger=true){
  return new Promise(resolve=>{
    const dlg=$('confirmDialog');
    if(!dlg){resolve(false);return}
    $('confirmTitle').textContent=title;
    $('confirmMessage').textContent=message;
    const okBtn=$('confirmOk');
    okBtn.textContent=okLabel;
    okBtn.className=danger?'danger':'';
    const done=val=>{dlg.close();resolve(val)};
    okBtn.onclick=()=>done(true);
    $('confirmCancel').onclick=()=>done(false);
    $('closeConfirm').onclick=()=>done(false);
    dlg.oncancel=e=>{e.preventDefault();done(false)};
    dlg.showModal();
  });
}
async function api(path,body){const response=await fetch('/api'+path,{method:body===undefined?'GET':'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},credentials:'same-origin',body:body===undefined?undefined:JSON.stringify(body)});let data;try{data=await response.json()}catch{throw new Error('Respons server terputus. Periksa riwayat sebelum mengulangi pembelian.')}if(!response.ok){if(response.status===401)showLogin();const code=data.errorCode||'';const message=data.error||'Request gagal';const err=new Error(code&&code!=='REQUEST_FAILED'?`${message} · ${code}`:message);err.errorCode=code;err.result=data.result;throw err}return data}
function showLogin(){$('shell').hidden=true;$('loginScreen').hidden=false;csrf=''}
const purchasePreferencesKey='gerbang-pln.purchase-preferences.v1';
function readPurchasePreferences(){try{const value=JSON.parse(localStorage.getItem(purchasePreferencesKey)||'{}');return value&&typeof value==='object'?value:{}}catch{return {}}}
function savePurchasePreferences(){
  const status=$('purchasePreferenceStatus');
  try{localStorage.setItem(purchasePreferencesKey,JSON.stringify({username:$('account').value,method:$('method').value}));if(status)status.textContent='Pilihan akun dan pembayaran tersimpan di browser ini.'}
  catch{if(status)status.textContent='Browser tidak mengizinkan penyimpanan pilihan. Pilih kembali akun setelah refresh.'}
}
function restorePurchaseMethod(){const method=readPurchasePreferences().method;if([...$('method').options].some(option=>option.value===method))$('method').value=method}
function fact(key,value){return `<div class="fact"><dt>${esc(fieldNames[key]||key.replaceAll('_',' '))}</dt><dd>${esc(value===true?'Ya':value===false?'Tidak':value??'—')}</dd></div>`}
function facts(data){return `<dl class="facts">${Object.entries(data||{}).filter(([,v])=>v!==null&&v!==''&&typeof v!=='object').map(([k,v])=>fact(k,v)).join('')}</dl>`}
function badge(status){return `<span class="pill ${esc(status)}">${esc(labels[status]||status)}</span>`}
function quotaView(q){
 if(!q)return '';
 if(!q.available)return '<div class="quota-card"><strong>Limit pembelian kWh</strong><p class="hint">'+esc(q.message||'Limit belum dapat dibaca. Coba cek pelanggan lagi.')+'</p></div>';
 const kwh=v=>v===null||v===undefined||v===''?'Belum tersedia':Number.isFinite(Number(v))?new Intl.NumberFormat('id-ID',{maximumFractionDigits:2}).format(Number(v))+' kWh':String(v);
 const max=Number(q.kwhMax),remaining=Number(q.kwhSisa),hasValues=q.kwhMax!=null&&q.kwhMax!==''&&q.kwhSisa!=null&&q.kwhSisa!==''&&Number.isFinite(max)&&max>0&&Number.isFinite(remaining)&&remaining>=0;
 const percent=hasValues?Math.max(0,Math.min(100,remaining/max*100)):null;
 const amounts=(q.denominations||[]).map(d=>Number(d.amount)).filter(n=>Number.isFinite(n)&&n>0);
 const smallest=amounts.length?Math.min(...amounts):0,largest=q.maxDenomination??Math.max(0,...amounts);
 return `<section class="quota-card"><div class="quota-heading"><strong>Sisa limit pembelian</strong>${hasValues?`<span>${new Intl.NumberFormat('id-ID',{maximumFractionDigits:1}).format(percent)}% tersisa</span>`:''}</div>${hasValues?`<progress class="quota-progress ${percent<20?'low':''}" max="${max}" value="${Math.min(max,remaining)}" aria-label="Sisa limit pembelian kWh">${percent}%</progress>`:''}${facts({'Sisa limit':kwh(q.kwhSisa),'Batas bulanan':kwh(q.kwhMax),'Sudah dibeli':kwh(q.kwhPakai)})}<div class="quota-nominal"><span>Nominal terkecil yang bisa dibeli sekarang</span><strong>${smallest>0?esc(money(smallest)):'Belum ada nominal tersedia'}</strong></div><div class="quota-nominal"><span>Nominal terbesar yang bisa dibeli sekarang</span><strong>${largest>0?esc(money(largest)):'Belum ada nominal tersedia'}</strong></div><p class="hint">Nominal mengikuti pilihan PLN, bukan perkiraan konversi kWh. Diperiksa ${esc(date(q.checkedAt))}.</p>${q.messageLimit?`<p class="hint">${esc(q.messageLimit)}</p>`:''}</section>`;
}
function syncQuotaFromOrder(o){
 const q=o.postPurchaseQuota;if(o.status!=='success'||!q||$('account').value!==o.username||$('meter').value.trim()!==o.meter)return;
 if(Number($('meterResult').dataset.quotaTime||0)>Number(q.checkedAt||0))return;
 const m={...(o.meterData||{}),purchaseQuota:q};$('meterResult').className='';$('meterResult').innerHTML=meterView(m);$('meterResult').dataset.quotaTime=q.checkedAt||0;applyDenominations(m);
}
const defaultAmountsHTML=$('amount').innerHTML;
function resetDenominations(){const selected=$('amount').value;$('amount').innerHTML=defaultAmountsHTML;if([...$('amount').options].some(o=>o.value===selected))$('amount').value=selected;updateKwhPreview()}
function denominationKwh(m,amount){return kwhText(m?.purchaseQuota?.denominations?.find(d=>String(d.amount)===String(amount))?.kwh)}
function updateKwhPreview(){const box=$('kwhPreview'),amount=$('amount').value;if(!checkedMeterData||!amount){box.hidden=true;box.innerHTML='';return}const energy=denominationKwh(checkedMeterData,amount);box.hidden=false;box.innerHTML=`<strong>${energy?`≈ ${esc(energy)}`:'kWh belum tersedia'}</strong><span>Estimasi dari PLN · ${esc(subsidyText(checkedMeterData))}. Jumlah final mengikuti struk pembelian.</span>`}
function applyDenominations(m){checkedMeterData=m;const q=m.purchaseQuota;if(q)$('meterResult').dataset.quotaTime=q.checkedAt||0;if(!q?.available){resetDenominations();return;}const selected=$('amount').value;$('amount').innerHTML='<option value="">Pilih nominal tersedia</option>'+q.denominations.map(d=>`<option value="${esc(d.amount)}">${esc(money(d.amount))} · ${esc(d.code||'PLN_'+d.amount)}${kwhText(d.kwh)?` · ≈${esc(kwhText(d.kwh))}`:''}</option>`).join('');if(q.denominations.some(d=>String(d.amount)===selected))$('amount').value=selected;else $('amount').value='';updateKwhPreview()}
function methodHintText(method){const hints={ALLOWALLET:'Dibayar langsung dari saldo Allo yang tertaut.',ALLOPAYLATER:'Dibayar otomatis dari limit Allo PayLater dengan tenor 1 bulan. Biaya dan jatuh tempo mengikuti penawaran Allo; limit harus aktif.',MOTIONPAY:accounts.some(a=>a.username===$('account').value&&a.motionPinConfigured)?'Dibayar langsung dari saldo MotionPay yang tertaut menggunakan PIN tersimpan.':'Dibayar langsung dari saldo MotionPay yang tertaut. Atur PIN di Akun & sesi atau isi saat konfirmasi.',BILPAY:'Selesaikan pembayaran di halaman BilPay. Pembayaran otomatis BilPay membutuhkan layanan integrasi terpisah.',CIMB:'Buat instruksi pembayaran CIMB Doku, lalu bayar melalui bank.',CIMB_TF:'Buat virtual account transfer CIMB, lalu bayar melalui bank.',NAGARI:'Buat instruksi pembayaran Nagari, lalu bayar melalui bank.'};return hints[method]||(method?'Instruksi pembayaran dari PLN Mobile (virtual account / halaman penyedia). Bayar lewat bank sesuai panduan, lalu cek status untuk mengambil token. Aplikasi tidak mendebit apa pun untuk metode ini.':'')}
function methodHint(){$('methodHint').textContent=methodHintText($('method').value);gatewayHint()}
const methodBaseLabels={};for(const opt of $('method').options)methodBaseLabels[opt.value]=opt.textContent;
const walletMethods=['ALLOWALLET','ALLOPAYLATER','MOTIONPAY'];
let gatewayHintSeq=0;
async function gatewayHint(){const username=$('account').value,seq=++gatewayHintSeq;if(!username)return;let res;try{res=await api('/payment-methods',{username})}catch{return}if(seq!==gatewayHintSeq||$('account').value!==username)return;renderPaymentMethods(res.methods||[])}
function renderPaymentMethods(list){const select=$('method'),current=select.value,byMethod={};for(const m of list)if(m.method)byMethod[m.method]=m;const known=Object.keys(methodBaseLabels).map(method=>{const entry=byMethod[method];let label=methodBaseLabels[method],disabled=false;if(entry){if(entry.active===false){disabled=true;label+=' · tidak tersedia'}else if(entry.linked===false&&walletMethods.includes(method)){disabled=true;label+=' · belum tertaut'}else if(typeof entry.fee==='number')label+=entry.fee>0?' · biaya '+money(entry.fee):' · tanpa biaya'}return `<option value="${esc(method)}"${disabled?' disabled':''}>${esc(label)}</option>`});const others=list.filter(m=>m.method&&!(m.method in methodBaseLabels)&&m.name).map(m=>{let label=m.name,disabled=false;if(m.active===false){disabled=true;label+=' · tidak tersedia'}else if(typeof m.fee==='number')label+=m.fee>0?' · biaya '+money(m.fee):' · tanpa biaya';return `<option value="${esc(m.method)}"${disabled?' disabled':''}>${esc(label)}</option>`});select.innerHTML=known.join('')+(others.length?`<optgroup label="Metode lain di PLN Mobile · transfer / virtual account">${others.join('')}</optgroup>`:'');const keep=[...select.options].find(o=>o.value===current);if(keep&&!keep.disabled)select.value=current;else{const first=[...select.options].find(o=>o.value&&!o.disabled);if(first){select.value=first.value;savePurchasePreferences();resetWallet()}}const entry=byMethod[select.value],notes=[];if(entry){if(entry.active===false)notes.push('PLN Mobile menonaktifkan metode ini'+(entry.description?': '+entry.description:'.'));else if(entry.linked===false&&walletMethods.includes(select.value))notes.push('Belum tertaut pada akun ini.');if(typeof entry.fee==='number')notes.push('Biaya admin PLN '+money(entry.fee)+'.')}$('methodHint').textContent=[methodHintText(select.value),...notes].join(' ').trim()}
function meterView(m){const primary={meter_id:m.meter_id||m.number,meter_no:m.meter_no||m.meter_kwh_number,energy_type:m.energy_type,energy:m.energy?m.energy+' VA':'—',type:m.type,address:m.address};const secondary=Object.fromEntries(Object.entries(m).filter(([k])=>!Object.hasOwn(primary,k)&&k!=='name'));return `<div class="customer-name">${esc(m.name||'Pelanggan PLN')}</div><p class="subtle-line">${esc(m.nama_kab||'')} ${esc(m.nama_prov||'')}</p><p class="subsidy-status ${m.is_subsidized===true?'subsidized':''}">Tarif: ${esc(subsidyText(m))}</p>${facts(primary)}${quotaView(m.purchaseQuota)}<details><summary>Semua parameter pelanggan</summary>${facts(secondary)}</details>`}
function renderAccounts(preferred=''){const selected=preferred||$('account').value||readPurchasePreferences().username;if($('countAccounts'))$('countAccounts').textContent=accounts.filter(a=>a.status==='ready').length;$('account').innerHTML=accounts.length?accounts.map(a=>`<option value="${esc(a.username)}">${esc(a.username)} · ${esc(labels[a.status]||a.status)}</option>`).join(''):'<option value="">Sambungkan akun dulu</option>';if(accounts.some(a=>a.username===selected))$('account').value=selected;$('accountList').innerHTML=accounts.map(a=>`<article class="card"><div class="card-title"><h2>${esc(a.username)}</h2>${badge(a.status)}</div>${facts({'Access token berlaku sampai':date(a.accessExpires),'Sesi berlaku sampai':date(a.refreshExpires),'Refresh terakhir':date(a.lastRefresh)})}<label class="account-switch"><input type="checkbox" data-auto="${esc(a.username)}" ${a.autoRefresh?'checked':''}> Auto refresh sesi</label><p class="hint">${esc(a.message||'Diperbarui 5 menit sebelum token habis.')}</p><div class="row"><button class="secondary small" data-refresh="${esc(a.username)}">Refresh</button><button class="ghost small" data-relogin="${esc(a.username)}">Login ulang</button><button class="danger small" data-delete-account="${esc(a.username)}">Hapus</button></div><details class="motion-settings"><summary>PIN MotionPay · ${a.motionPinConfigured?'tersimpan':'belum diatur'}</summary><form data-motion-form="${esc(a.username)}"><label>PIN MotionPay<input name="motionPin" type="password" inputmode="numeric" autocomplete="off" pattern="[0-9]{6}" minlength="6" maxlength="6" placeholder="6 digit PIN MotionPay" required></label><p class="hint">Disimpan terenkripsi di perangkat ini dan digunakan saat kamu mengonfirmasi pembayaran.</p><div class="row"><button class="secondary small" type="submit">Simpan PIN</button>${a.motionPinConfigured?`<button class="ghost small" type="button" data-remove-motion="${esc(a.username)}">Hapus PIN tersimpan</button>`:''}</div></form></details></article>`).join('')||'<div class="card empty">Belum ada akun. Sambungkan akun di bawah.</div>'}
function resetWallet(){const method=$('method').value;const name=paymentNames[method]||method;$('walletStatus').hidden=!['ALLOWALLET','MOTIONPAY'].includes(method);$('walletSummary').textContent=`Saldo ${name} belum dicek`}
function renderAnalytics(){
  const chartEl=$('perfBarChart'),gaugeSvg=$('successGaugeSvg');
  if(!chartEl||!gaugeSvg)return;
  const days=[];
  const nowDate=new Date();
  for(let i=6;i>=0;i--){
    const d=new Date(nowDate.getFullYear(),nowDate.getMonth(),nowDate.getDate()-i);
    const key=`${d.getFullYear()}-${String(d.getMonth()+1).padStart(2,'0')}-${String(d.getDate()).padStart(2,'0')}`;
    const label=d.toLocaleDateString('id-ID',{weekday:'short'});
    days.push({key,label,count:0,total:0});
  }
  const map=Object.fromEntries(days.map(d=>[d.key,d]));
  for(const o of orders){
    if(!o.created)continue;
    const d=new Date(o.created);
    const key=`${d.getFullYear()}-${String(d.getMonth()+1).padStart(2,'0')}-${String(d.getDate()).padStart(2,'0')}`;
    if(map[key]){map[key].count++;map[key].total+=(o.total||o.amount||0);}
  }
  let peak=days[days.length-1];
  for(const d of days){if(d.total>peak.total||(d.total===peak.total&&d.count>peak.count))peak=d;}
  const maxVal=Math.max(1,...days.map(d=>d.total||d.count));
  chartEl.innerHTML=days.map(d=>{
    const val=d.total||d.count;
    const pct=val>0?Math.max(14,Math.round((val/maxVal)*100)):8;
    const active=d.key===peak.key&&val>0;
    return `<div class="bar-col ${active?'active':''}" title="${esc(d.label)}: ${d.count} order · ${esc(money(d.total))}"><div class="bar-track"><div class="bar-fill" data-pct="${pct}"></div></div><span class="bar-label">${esc(d.label)}</span></div>`;
  }).join('');
  // The page CSP forbids style attributes, so bar heights are applied through
  // the CSSOM after the markup lands; an inline style would be dropped.
  chartEl.querySelectorAll('.bar-fill').forEach(el=>{el.style.height=el.dataset.pct+'%'});
  if($('chartPeakLabel'))$('chartPeakLabel').textContent=peak.count>0?`Puncak ${peak.label}: ${peak.count} order`:'Belum ada transaksi 7 hari terakhir';
  if($('chartPeakTotal'))$('chartPeakTotal').textContent=money(peak.total);

  const totalOrders=orders.length;
  const successCount=orders.filter(o=>o.status==='success').length;
  const rate=totalOrders>0?Math.round((successCount/totalOrders)*1000)/10:0;
  if($('successRateValue'))$('successRateValue').textContent=rate.toFixed(rate%1===0?0:1)+'%';
  if($('countH2H'))$('countH2H').textContent=orders.filter(o=>!!o.refId).length;
  if($('countDash'))$('countDash').textContent=orders.filter(o=>!o.refId).length;

  const activeSegs=Math.round((rate/100)*12);
  const ramp=['#2073F3','#2073F3','#2073F3','#2073F3','#2073F3','#4B91FA','#78AFFD','#A5CAFD','#C9DEFD','#D6E5FE','#E3EEFE','#EEF4FF'];
  const cx=120,cy=114,rOut=96,rIn=66,segCount=12,gapDeg=3.2;
  const step=180/segCount;
  let paths='';
  for(let i=0;i<segCount;i++){
    const a1=(180+i*step+gapDeg/2)*Math.PI/180;
    const a2=(180+(i+1)*step-gapDeg/2)*Math.PI/180;
    const x1=cx+rOut*Math.cos(a1),y1=cy+rOut*Math.sin(a1);
    const x2=cx+rOut*Math.cos(a2),y2=cy+rOut*Math.sin(a2);
    const x3=cx+rIn*Math.cos(a2),y3=cy+rIn*Math.sin(a2);
    const x4=cx+rIn*Math.cos(a1),y4=cy+rIn*Math.sin(a1);
    const fill=i<activeSegs?ramp[i]:'#F3F4F6';
    paths+=`<path d="M${x1.toFixed(1)},${y1.toFixed(1)} A${rOut},${rOut} 0 0,1 ${x2.toFixed(1)},${y2.toFixed(1)} L${x3.toFixed(1)},${y3.toFixed(1)} A${rIn},${rIn} 0 0,0 ${x4.toFixed(1)},${y4.toFixed(1)} Z" fill="${fill}" rx="4"/>`;
  }
  gaugeSvg.innerHTML=paths;
}
function renderHistory(){
  const query=$('search').value.trim().toLowerCase();
  const list=orders.filter(o=>{
    if(historyStatusFilter==='success'&&o.status!=='success')return false;
    if(historyStatusFilter==='pending_group'&&!['pending','unknown','processing','awaiting_payment','awaiting_otp'].includes(o.status))return false;
    if(historyStatusFilter==='failed_group'&&!['failed','prepare_failed','payment_setup_failed','closed'].includes(o.status))return false;
    const customer=receiptData(o).value('consumer_name','name')||o.meterData?.name||'';
    return `${o.transactionNo||''} ${o.refId||''} ${o.id} ${o.meter} ${o.username} ${customer}`.toLowerCase().includes(query);
  });
  const rowHTML=o=>{
    const customer=receiptData(o).value('consumer_name','name')||o.meterData?.name;
    const title=customer||o.meter;
    const secondary=customer?`${o.transactionNo||o.id.slice(0,16)} · ${o.meter}`:o.transactionNo||o.id.slice(0,22);
    return `<button class="history-row" data-order="${esc(o.id)}"><span><b>${esc(title)}</b><small>${esc(secondary)}</small></span><span class="date">${esc(date(o.created))}<small>${esc(methodLabel(o))}</small></span><span class="amount"><b>${esc(money(o.total||o.amount))}</b><small>${esc(o.username)}</small></span><span class="right">${badge(o.status==='pending'&&o.canRetry?'pending_retry':o.status)}</span></button>`;
  };
  const totalPages=Math.max(1,Math.ceil(list.length/ORDERS_PAGE_SIZE));
  if(ordersPage>=totalPages)ordersPage=totalPages-1;
  if(ordersPage<0)ordersPage=0;
  const pageItems=list.slice(ordersPage*ORDERS_PAGE_SIZE,(ordersPage+1)*ORDERS_PAGE_SIZE);
  $('historyList').innerHTML=pageItems.length?pageItems.map(rowHTML).join(''):'<div class="empty"><h3>Belum ada transaksi</h3><p>Pembelian dan status token akan tercatat di sini.</p></div>';
  if($('ordersPageInfo'))$('ordersPageInfo').textContent=`Hal ${ordersPage+1} / ${totalPages} (${list.length} transaksi)`;
  if($('ordersPrev'))$('ordersPrev').disabled=ordersPage===0;
  if($('ordersNext'))$('ordersNext').disabled=ordersPage>=totalPages-1;
  if($('recentHistoryList'))$('recentHistoryList').innerHTML=orders.length?orders.slice(0,5).map(rowHTML).join(''):'<div class="empty"><h3>Belum ada transaksi</h3><p>Pembelian dan status token akan tercatat di sini.</p></div>';
  if($('navHistoryCount'))$('navHistoryCount').textContent=orders.length;
  const success=orders.filter(o=>o.status==='success');
  $('countSuccess').textContent=success.length;
  $('totalSuccess').textContent=money(success.reduce((sum,o)=>sum+(o.total||o.amount),0));
  $('countPending').textContent=orders.filter(o=>['unknown','pending','processing','awaiting_payment','awaiting_otp'].includes(o.status)).length;
  renderAnalytics();
}
let deepLinkHandled=false;
async function load(){const me=await api('/me');csrf=me.csrf;accounts=me.accounts;$('loginScreen').hidden=true;$('shell').hidden=false;renderAccounts(me.paymentUsername);if(typeof renderPLNAccounts==='function')renderPLNAccounts();resetWallet();methodHint();orders=(await api('/orders')).orders;renderHistory();if(!deepLinkHandled){deepLinkHandled=true;const p=new URLSearchParams(location.search);const tab=p.get('tab'),ord=p.get('order');if(tab&&$(tab))switchTab(tab);if(ord){switchTab('history');const found=orders.find(x=>x.id===ord||x.transactionNo===ord||x.refId===ord);if(found)openOrder(found);else{$('search').value=ord;renderHistory()}}}}
async function refreshHistory(){orders=(await api('/orders')).orders;renderHistory()}
function setHoldFailedUI(val){
  const strVal=String(!!val);
  $('holdFailedOrders').value=strVal;
  if($('holdFailedTabs'))$('holdFailedTabs').querySelectorAll('[data-hold-failed]').forEach(b=>b.classList.toggle('active',b.dataset.holdFailed===strVal));
}
if($('holdFailedTabs'))$('holdFailedTabs').onclick=e=>{const b=e.target.closest('[data-hold-failed]');if(b)setHoldFailedUI(b.dataset.holdFailed==='true')};
function switchTab(tab){for(const name of ['dashboard','history','pln-data','accounts','integration','webhooks','settings'])$(name).hidden=name!==tab;document.querySelectorAll('[data-tab]').forEach(el=>el.classList.toggle('active',el.dataset.tab===tab));if(tab==='settings'&&typeof loadPaymentSettings==='function')loadPaymentSettings().catch(e=>toast(e.message));if(tab==='settings')api('/order/settings').then(s=>{setHoldFailedUI(s.holdFailedOrders);if($('accountDelaySeconds'))$('accountDelaySeconds').value=String(s.accountDelaySeconds||0)}).catch(e=>toast(e.message));if(tab==='webhooks'&&typeof loadWebhooks==='function')loadWebhooks().catch(e=>toast(e.message));if(tab==='webhooks'&&typeof loadGoogleSheets==='function')loadGoogleSheets().catch(e=>toast(e.message));if(tab==='integration'&&typeof loadIntegration==='function')loadIntegration().catch(e=>toast(e.message));if(tab==='integration'&&typeof loadProductCatalog==='function')loadProductCatalog().catch(e=>toast(e.message))}
async function run(button,work){if(button?.disabled)return;const original=button?.innerHTML;if(button){button.disabled=true;button.textContent='Memproses…'}try{await work()}catch(e){toast(e.message)}finally{if(button){button.disabled=false;button.innerHTML=original}}}
function canCloseUnpaid(o){if(o.canRetry)return false;return o.status==='unknown'||(['pending','awaiting_payment'].includes(o.status)&&o.created>0&&Date.now()-o.created>=300000)}
function openOrder(o){
  syncQuotaFromOrder(o);
  const previousTab=currentOrder?.id===o.id?document.querySelector('[data-detail-tab].active')?.dataset.detailTab:null;
  currentOrder=o;
  const savedMotionPIN=accounts.some(a=>a.username===o.username&&a.motionPinConfigured);
  const quoted=o.status==='quoted';
  const expired=quoted&&o.expires<Date.now();
  $('dialogTitle').textContent=quoted?'Konfirmasi pembelian':'Detail transaksi';
  $('orderDialog').classList.toggle('detail-dialog',!quoted);
  let content;
  if(quoted){
    content=`${badge(expired?'unknown':o.status)}${facts({'Nomor transaksi':o.transactionNo||'—','ID sistem':o.id,'Pelanggan':o.meterData?.name||'—','Nomor meter / ID':o.meter,'Kode produk':'PLN_'+o.amount,'Nominal':money(o.amount),'Energi perkiraan':denominationKwh(o.meterData,o.amount)||'Belum tersedia','Status subsidi':subsidyText(o.meterData),'Biaya layanan':money(o.fee),'Pembayaran':methodLabel(o)})}<div class="total"><span>Total pembayaran</span><span>${esc(money(o.total))}</span></div><p class="notice">${expired?'Penawaran sudah kedaluwarsa. Buat penawaran baru sebelum membayar.':(o.method==='ALLOPAYLATER'?'Tombol Bayar menggunakan limit Allo PayLater tenor 1 bulan dengan biaya dari penawaran Allo. Total di atas adalah pembayaran PLN; rincian pelunasan tersedia setelah penawaran Allo diterima.':(['ALLOWALLET','MOTIONPAY'].includes(o.method)?'Tombol Bayar akan memotong saldo dompet yang tertaut. Periksa pelanggan dan total sebelum membayar.':'Tombol ini menyiapkan instruksi pembayaran penyedia. Periksa pelanggan dan nominal sebelum melanjutkan.'))}</p>${o.method==='MOTIONPAY'&&!expired?'<label>PIN MotionPay'+(savedMotionPIN?' (opsional, ganti untuk transaksi ini)':'')+'<input id="paymentPIN" type="password" inputmode="numeric" autocomplete="off" maxlength="6" pattern="[0-9]{6}" placeholder="6 digit PIN MotionPay"></label><p class="hint">'+(savedMotionPIN?'PIN tersimpan akan digunakan jika kolom dikosongkan.':'Atur PIN di Akun & sesi agar tidak perlu memasukkan ulang. PIN yang diisi di sini hanya dipakai sekali.')+'</p>':''}`;
  }else{
    content=`<div class="detail-tabs" role="tablist" aria-label="Tampilan transaksi"><button type="button" class="active" data-detail-tab="detail" role="tab" aria-selected="true" aria-controls="detailView">Transaksi</button><button type="button" data-detail-tab="webhook" role="tab" aria-selected="false" aria-controls="webhookView">Webhook</button><button type="button" data-detail-tab="json" role="tab" aria-selected="false" aria-controls="jsonView">JSON</button></div><div id="detailView" role="tabpanel">${renderReceipt(o)}</div><div id="webhookView" role="tabpanel" hidden><div class="json-toolbar"><span>Pengiriman status order</span><button type="button" class="secondary small" id="replayOrderWebhook">Kirim status sekarang</button></div><div id="orderWebhookEvents" class="delivery-list"><p class="hint">Memuat pengiriman…</p></div></div><div id="jsonView" role="tabpanel" hidden><div class="json-toolbar"><span>Data transaksi & struk</span><button type="button" class="secondary small" id="copyJSON">Salin JSON</button></div><pre id="jsonContent"></pre></div>`;
  }
  if(o.status==='awaiting_otp'&&o.alloOtp)content+=renderAlloOTP(o);
  if(quoted&&!expired)content+='<p class="hint" id="quoteCountdown"></p>';
  $('dialogContent').innerHTML=content;
  $('dialogActions').innerHTML=quoted?'<button class="ghost" id="cancelOrder">Kembali</button>'+(expired?'':'<button id="payOrder">'+(['ALLOWALLET','ALLOPAYLATER','MOTIONPAY'].includes(o.method)?'Bayar ':'Buat instruksi ')+esc(money(o.total))+'</button>'):'<button class="ghost" id="dismissOrder">Tutup</button>'+(['pending','processing','unknown','awaiting_payment','awaiting_otp','closed','payment_setup_failed','failed'].includes(o.status)?'<button id="checkOrder">Cek status</button>':'')+(o.status==='closed'?'<button id="newQuote">Buat penawaran baru</button>':'')+(o.status==='success'?'<button id="refreshQuota">Perbarui limit</button>':'');
  if(expired||o.canRetry)$('dialogActions').innerHTML+='<button id="retryOrder">Order ulang</button>';
  $('dialogActions').innerHTML+='<a class="secondary small" target="_blank" rel="noopener" href="/diagnostics.html?order='+encodeURIComponent(o.id)+'">Diagnostik</a>';
  if(!$('orderDialog').open)$('orderDialog').showModal();
  if(!quoted){
    const json=JSON.stringify(receiptJSON(o),null,2);
    $('jsonContent').textContent=json;
    const selectDetailTab=tab=>{
      document.querySelectorAll('[data-detail-tab]').forEach(button=>{
        const active=button.dataset.detailTab===tab;
        button.classList.toggle('active',active);
        button.setAttribute('aria-selected',String(active));
      });
      $('detailView').hidden=tab!=='detail';
	  $('webhookView').hidden=tab!=='webhook';
      $('jsonView').hidden=tab!=='json';
    };
    document.querySelectorAll('[data-detail-tab]').forEach(button=>button.onclick=()=>selectDetailTab(button.dataset.detailTab));
	if(previousTab==='json'||previousTab==='webhook')selectDetailTab(previousTab);
    $('copyJSON').onclick=()=>run($('copyJSON'),async()=>{await navigator.clipboard.writeText(json);toast('JSON disalin')});
	if(typeof loadOrderWebhooks==='function')loadOrderWebhooks(o.id).catch(e=>{if($('orderWebhookEvents'))$('orderWebhookEvents').textContent=e.message});
  }
  if($('alloOTPForm'))$('alloOTPForm').onsubmit=e=>{e.preventDefault();submitAlloOTP(false)};
  if($('resendAlloOTP'))$('resendAlloOTP').onclick=()=>submitAlloOTP(true);
  updateAlloOTPResend();
  if($('copyVA'))$('copyVA').onclick=()=>run($('copyVA'),async()=>{await navigator.clipboard.writeText(String(o.va));toast('Virtual account disalin')});
  const token=receiptData(o).value('token');
  if($('copyToken'))$('copyToken').onclick=()=>run($('copyToken'),async()=>{await navigator.clipboard.writeText(String(token));toast('Token disalin')});
  if($('downloadOrderInvoice'))$('downloadOrderInvoice').onclick=()=>run($('downloadOrderInvoice'),async()=>{const response=await fetch('/api/invoice?'+new URLSearchParams({order:o.id}),{credentials:'same-origin'});if(!response.ok){let message='Faktur belum tersedia';try{message=(await response.json()).error||message}catch{}throw new Error(message)}if(!response.headers.get('Content-Type')?.includes('application/pdf'))throw new Error('Respons faktur bukan PDF');const blob=await response.blob(),href=URL.createObjectURL(blob),link=document.createElement('a');link.href=href;link.download='faktur-pln.pdf';link.click();setTimeout(()=>URL.revokeObjectURL(href),60000)});
  if($('confirmUnpaid'))$('confirmUnpaid').onchange=()=>{$('closeUnpaid').disabled=!$('confirmUnpaid').checked};
  if($('closeUnpaid'))$('closeUnpaid').onclick=()=>run($('closeUnpaid'),async()=>{if(!$('confirmUnpaid').checked)return;busy=true;try{const updated=await api('/order/close-unpaid',{id:o.id,noDebitConfirmed:true});requestID='';openOrder(updated);await refreshHistory();toast('Catatan ditutup. Kamu bisa membuat penawaran baru.')}finally{busy=false}});
  if($('newQuote'))$('newQuote').onclick=()=>{requestID='';$('account').value=o.username;$('meter').value=o.meter;$('amount').value=String(o.amount);$('method').value=o.method;savePurchasePreferences();methodHint();resetWallet();closeDialog();switchTab('history');$('purchaseForm').requestSubmit($('prepare'))};
  if($('retryOrder'))$('retryOrder').onclick=()=>run($('retryOrder'),async()=>{busy=true;try{const updated=await api('/order/retry',{id:o.id,attemptId:o.attemptId});openOrder(updated);await refreshHistory();toast(updated.status==='success'?'Token sudah tersedia. Pembayaran ulang tidak diperlukan.':updated.status==='quoted'?'Periksa penawaran pengganti, lalu tekan Bayar.':'Status order pengganti ditampilkan.')}catch(err){if(err.result?.id)openOrder(err.result);throw err}finally{busy=false}});
  if($('cancelOrder'))$('cancelOrder').onclick=closeDialog;
  if($('dismissOrder'))$('dismissOrder').onclick=closeDialog;
  if($('payOrder'))$('payOrder').onclick=payOrder;
  if($('refreshQuota'))$('refreshQuota').onclick=()=>run($('refreshQuota'),async()=>{const updated=await api('/order/status',{id:o.id});openOrder(updated);await refreshHistory()});
  if($('checkOrder'))$('checkOrder').onclick=()=>run($('checkOrder'),async()=>{const updated=await api('/order/status',{id:o.id});openOrder(updated);await refreshHistory()});
}
function closeDialog(){if(!busy)$('orderDialog').close()}
function renderAlloOTP(o){
  const needsSend=o.alloOtp.sendRequired;
  return `<section class="card" id="alloOTPPanel"><h3>Verifikasi OTP Allo</h3><p class="hint">${needsSend?'Klik Kirim OTP untuk menerima kode dari Allo.':'Masukkan 6 digit OTP yang dikirim Allo. Verifikasi ini melanjutkan transaksi yang sama.'}</p><form id="alloOTPForm"><label>Kode OTP<input id="alloOTPInput" type="text" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}" minlength="6" maxlength="6" required placeholder="6 digit OTP" ${needsSend?'disabled':''}></label><div class="row"><button id="verifyAlloOTP" ${needsSend?'disabled':''}>Verifikasi OTP</button><button id="resendAlloOTP" class="secondary" type="button">Kirim OTP</button></div><p class="hint">Kode OTP hanya dipakai untuk verifikasi ini dan tidak disimpan.</p></form></section>`;
}
function updateAlloOTPResend(){
  const button=$('resendAlloOTP'), challenge=currentOrder?.alloOtp;
  if(!button||!challenge)return;
  const seconds=Math.max(0,Math.ceil((Number(challenge.resendAt||0)-Date.now())/1000));
  button.disabled=busy||!challenge.canResend||seconds>0;
  button.textContent=!challenge.canResend?'Batas kirim ulang tercapai':seconds>0?`Kirim ulang (${seconds} dtk)`:challenge.sendRequired?'Kirim OTP':'Kirim ulang OTP';
}
setInterval(updateAlloOTPResend,1000);
async function submitAlloOTP(resend){
  if(busy||currentOrder?.status!=='awaiting_otp')return;
  let otp=resend?'':$('alloOTPInput').value.trim();
  if(!resend&&!/^[0-9]{6}$/.test(otp)){toast('Masukkan OTP Allo 6 digit');$('alloOTPInput').focus();return}
  const o=currentOrder;
  $('alloOTPInput').value='';busy=true;
  $('verifyAlloOTP').disabled=true;updateAlloOTPResend();$('closeDialog').disabled=true;
  try{
    const updated=await api(resend?'/order/otp/resend':'/order/otp',{id:o.id,attemptId:o.attemptId,challengeId:o.alloOtp.challengeId,...(resend?{}:{otp})});
    openOrder(updated);await refreshHistory();
    toast(updated.status==='success'?'Pembelian berhasil':resend?'OTP dikirim oleh Allo':'Verifikasi terkirim. Menunggu token PLN.');
  }catch(e){
    if(e.result?.id)openOrder(e.result);
    else{try{const updated=await api('/order/status',{id:o.id});openOrder(updated)}catch{}}
    toast(e.message);
  }finally{
    otp='';busy=false;$('closeDialog').disabled=false;
    if($('verifyAlloOTP'))$('verifyAlloOTP').disabled=!!currentOrder?.alloOtp?.sendRequired;
    updateAlloOTPResend();
  }
}
async function payOrder(){if(busy)return;let paymentPin=$('paymentPIN')?.value||'';if(currentOrder.method==='MOTIONPAY'&&!/^[0-9]{6}$/.test(paymentPin)&&!(paymentPin===''&&accounts.some(a=>a.username===currentOrder.username&&a.motionPinConfigured))){toast('Masukkan PIN MotionPay 6 digit');$('paymentPIN')?.focus();return}if($('paymentPIN'))$('paymentPIN').value='';busy=true;const o=currentOrder;$('payOrder').disabled=true;$('payOrder').textContent='Pembayaran diproses…';$('closeDialog').disabled=true;$('cancelOrder').disabled=true;try{const result=await api('/order/pay',{id:o.id,attemptId:o.attemptId,total:o.total,paymentPin});openOrder(result);requestID='';await refreshHistory()}catch(e){if(e.result?.id)openOrder(e.result);else{$('dialogActions').innerHTML='<button class="secondary" id="recoverOrder">Lihat riwayat</button>';$('recoverOrder').onclick=()=>{closeDialog();refreshHistory().catch(err=>toast(err.message))}}toast(e.message)}finally{paymentPin='';busy=false;$('closeDialog').disabled=false}}
$('orderDialog').addEventListener('cancel',e=>{if(busy)e.preventDefault()});$('closeDialog').onclick=closeDialog;
$('loginForm').onsubmit=e=>{e.preventDefault();run(e.submitter,async()=>{try{const d=await api('/login',{password:$('loginPassword').value});csrf=d.csrf;$('loginPassword').value='';$('loginError').textContent='';await load()}catch(err){$('loginError').textContent=err.message}})};
$('logout').onclick=()=>run($('logout'),async()=>{await api('/logout',{});showLogin()});
document.querySelectorAll('[data-tab]').forEach(b=>b.onclick=()=>switchTab(b.dataset.tab));$('reload').onclick=()=>run($('reload'),load);$('search').oninput=()=>{ordersPage=0;renderHistory()};
function invalidateMeter(){checkedMeterData=null;$('meterResult').dataset.quotaTime='0';resetDenominations();$('meterBadge').textContent='Belum dicek';$('meterBadge').className='pill';$('meterResult').innerHTML='<p class="hint">Data pelanggan berubah. Klik Cek pelanggan untuk memperbarui detail dan limit kWh.</p>'} $('account').onchange=()=>{savePurchasePreferences();resetWallet();methodHint();invalidateMeter()};$('meter').addEventListener('input',invalidateMeter);$('amount').onchange=updateKwhPreview;$('method').onchange=()=>{savePurchasePreferences();resetWallet();methodHint()};restorePurchaseMethod();resetWallet();methodHint();
if($('checkAllBalances'))$('checkAllBalances').onclick=()=>run($('checkAllBalances'),async()=>{
  const d=await api('/balance/all',{});
  if($('totalAlloWallet'))$('totalAlloWallet').textContent=money(d.totalAlloWallet);
  if($('totalAlloPayLater'))$('totalAlloPayLater').textContent=money(d.totalAlloPayLater);
  const peak=(amount,user)=>amount>0?`Terbesar satu akun ${money(amount)}${user?' · '+esc(user):''}`:'Belum ada akun dengan saldo terbaca';
  if($('maxAlloWalletNote'))$('maxAlloWalletNote').textContent=peak(d.maxAlloWallet,d.maxAlloWalletAccount);
  if($('maxAlloPayLaterNote'))$('maxAlloPayLaterNote').textContent=peak(d.maxAlloPayLater,d.maxAlloPayLaterAccount);
  if($('maxSingleOrder'))$('maxSingleOrder').textContent=money(d.maxSingleOrder);
  if($('maxSingleOrderNote'))$('maxSingleOrderNote').textContent=d.maxSingleOrder>0?`Lewat ${esc(paymentNames[d.maxSingleOrderMethod]||d.maxSingleOrderMethod)} di akun ${esc(d.maxSingleOrderAccount)}`:'Tidak ada akun yang saldonya terbaca; order bisa gagal';
  const fmt=w=>w?.readable?`<b>${esc(money(w.amount))}</b>${w.balanceType==='cached_limit'?'<small>Cache terakhir</small>':''}`:w?.isBinded?'<small>Tertaut · belum terbaca</small>':'<small>Belum tertaut</small>';
  const rows=(d.accounts||[]).map(a=>`<div class="balance-account-row"><span><b>${esc(a.username)}</b></span><span>${fmt(a.alloWallet)}<small>Allo Wallet</small></span><span>${fmt(a.alloPayLater)}<small>Allo PayLater</small></span><span>${fmt(a.motionPay)}<small>MotionPay</small></span><span class="right">${badge(a.status)}</span></div>`);
  if($('allBalancesList'))$('allBalancesList').innerHTML=rows.length?`<div class="table-strip balance-strip"><span>Akun PLN</span><span>Allo Wallet</span><span>Limit PayLater</span><span>MotionPay</span><span>Status</span></div>`+rows.join(''):'<p class="hint">Belum ada akun PLN tersambung.</p>';
  toast('Saldo gabungan diperbarui ('+(d.accountCount||0)+' akun)');
});
$('checkWallet').onclick=()=>run($('checkWallet'),async()=>{const d=await api('/balance',{username:$('account').value,method:$('method').value});const name=paymentNames[d.method]||d.method;$('walletSummary').textContent=d.isBinded?(d.readable?`Saldo ${name}: ${money(d.amount)}`:`${name} terhubung · saldo belum terbaca`):`${name} belum terhubung`});
$('checkMeter').onclick=()=>run($('checkMeter'),async()=>{if(!$('account').reportValidity()||!$('meter').reportValidity())return;const m=await api('/meter',{username:$('account').value,meter:$('meter').value.trim()});$('meterResult').className='';$('meterResult').innerHTML=meterView(m);applyDenominations(m);$('meterBadge').textContent='Meter valid';$('meterBadge').className='pill success'});
$('purchaseForm').onsubmit=e=>{e.preventDefault();run(e.submitter,async()=>{const params={username:$('account').value,meter:$('meter').value.trim(),amount:Number($('amount').value),method:$('method').value};const fp=JSON.stringify(params);if(!requestID||fp!==requestFingerprint){requestID=crypto.randomUUID();requestFingerprint=fp}try{const o=await api('/order/prepare',{...params,id:requestID});if(o.meterData){$('meterResult').className='';$('meterResult').innerHTML=meterView(o.meterData);applyDenominations(o.meterData)}if(o.status==='prepare_failed'||(o.status==='quoted'&&o.expires<Date.now()))requestID='';openOrder(o);await refreshHistory()}catch(err){if(err.result?.id){requestID='';if(err.result.meterData){$('meterResult').innerHTML=meterView(err.result.meterData);applyDenominations(err.result.meterData)}openOrder(err.result)}await refreshHistory().catch(()=>{});throw err}})};
$('historyList').onclick=e=>{const row=e.target.closest('[data-order]');if(row){const o=orders.find(o=>o.id===row.dataset.order);if(o)openOrder(o)}};
$('accountList').addEventListener('submit',e=>{const form=e.target.closest('[data-motion-form]');if(!form)return;e.preventDefault();run(e.submitter,async()=>{const input=form.elements.motionPin;const pin=input.value;input.value='';await api('/account/motion-pin',{username:form.dataset.motionForm,paymentPin:pin});await load();toast('PIN MotionPay tersimpan terenkripsi')})});
function setLoginMode(mode){
  $('loginMode').value=mode;
  if($('loginModeTabs'))$('loginModeTabs').querySelectorAll('[data-login-mode]').forEach(b=>b.classList.toggle('active',b.dataset.loginMode===mode));
  const input=$('plnSecret');
  if(input)input.placeholder=mode==='otp'?'Masukkan kode OTP WhatsApp':'Masukkan 6 digit PIN PLN';
  const lbl=$('secretLabel');
  if(lbl&&lbl.firstChild&&lbl.firstChild.nodeType===3)lbl.firstChild.textContent=mode==='otp'?'Kode OTP':'PIN PLN';
}
function openAccountLoginModal(prefillPhone=''){
  const dlg=$('accountLoginDialog');
  if(!dlg)return;
  $('accountLoginTitle').textContent=prefillPhone?'Login ulang akun PLN':'Sambungkan akun PLN';
  $('phone').value=prefillPhone||'';
  $('plnSecret').value='';
  setLoginMode('pin');
  dlg.showModal();
  if(prefillPhone)$('plnSecret').focus(); else $('phone').focus();
}
if($('openAccountLogin'))$('openAccountLogin').onclick=()=>openAccountLoginModal('');
if($('closeAccountLogin'))$('closeAccountLogin').onclick=()=>$('accountLoginDialog')?.close();
if($('loginModeTabs'))$('loginModeTabs').onclick=e=>{const b=e.target.closest('[data-login-mode]');if(b)setLoginMode(b.dataset.loginMode)};
$('accountList').onclick=async e=>{
  const del=e.target.closest('[data-delete-account]');
  if(del){
    const user=del.dataset.deleteAccount;
    const ok=await confirmModal('Hapus akun PLN?',`Akun ${user} akan dihapus dari daftar akun tersimpan di vault lokal. Riwayat transaksi lama tetap aman.`,'Hapus akun',true);
    if(ok)run(del,async()=>{await api('/account/delete',{username:user});await load();toast('Akun '+user+' dihapus')});
    return;
  }
  const remove=e.target.closest('[data-remove-motion]');
  if(remove){run(remove,async()=>{await api('/account/motion-pin',{username:remove.dataset.removeMotion,clearPin:true});await load();toast('PIN tersimpan dihapus')});return}
  const refresh=e.target.closest('[data-refresh]'),login=e.target.closest('[data-relogin]');
  if(refresh)run(refresh,async()=>{await api('/account/refresh',{username:refresh.dataset.refresh});await load();toast('Sesi berhasil diperbarui')});
  if(login){openAccountLoginModal(login.dataset.relogin)}
};
$('accountList').onchange=e=>{if(e.target.dataset.auto)run(null,async()=>{try{await api('/account/auto',{username:e.target.dataset.auto,enabled:e.target.checked})}catch(err){e.target.checked=!e.target.checked;throw err}})};
$('requestOTP').onclick=()=>run($('requestOTP'),async()=>{if(!$('phone').reportValidity())return;await api('/account/login',{username:$('phone').value.trim(),mode:'request',channel:'wa'});setLoginMode('otp');$('plnSecret').value='';$('plnSecret').focus();toast('Permintaan OTP terkirim. Masukkan kode yang diterima.')});
$('plnLogin').onsubmit=e=>{e.preventDefault();run(e.submitter,async()=>{await api('/account/login',{username:$('phone').value.trim(),mode:$('loginMode').value,secret:$('plnSecret').value});$('plnSecret').value='';$('accountLoginDialog')?.close();await load();toast('Akun tersambung')})};
$('passwordForm').onsubmit=e=>{e.preventDefault();run(e.submitter,async()=>{await api('/password',{current:$('currentPassword').value,password:$('newPassword').value});$('passwordForm').reset();toast('Password diperbarui')})};
load().catch(e=>{if(csrf)toast(e.message)});
setInterval(()=>{if(csrf&&!document.hidden&&!busy&&!document.querySelector('.motion-settings[open]'))load().catch(()=>{})},60000);
let statusChecking=false;
setInterval(async()=>{if(!csrf||document.hidden||busy||statusChecking||$('resolveOrder')?.open||!$('orderDialog').open||!currentOrder||!['pending','processing','unknown','awaiting_payment'].includes(currentOrder.status))return;statusChecking=true;try{const id=currentOrder.id,attempt=currentOrder.attemptId;const updated=await api('/order/status',{id});if($('orderDialog').open&&currentOrder?.id===id&&currentOrder?.attemptId===attempt)openOrder(updated);await refreshHistory()}catch{}finally{statusChecking=false}},15000);


setInterval(()=>{if(busy||!$('orderDialog').open||currentOrder?.status!=='quoted')return;const left=Math.max(0,Math.ceil((currentOrder.expires-Date.now())/1000));if($('quoteCountdown'))$('quoteCountdown').textContent='Penawaran berlaku '+Math.floor(left/60)+':'+String(left%60).padStart(2,'0')+' lagi';if(left===0&&$('payOrder'))openOrder({...currentOrder,canRetry:true})},1000);

if($('syncPLNToHistory'))$('syncPLNToHistory').onclick=()=>run($('syncPLNToHistory'),async()=>{const res=await api('/pln-history/import',{username:'',page:50});await load();toast(`Sinkron PLN selesai (${res.pages||0} hal): ${res.imported||0} baru, ${res.skipped||0} sudah ada`)});
if($('importPLNHistoryBtn'))$('importPLNHistoryBtn').onclick=()=>run($('importPLNHistoryBtn'),async()=>{const res=await api('/pln-history/import',{username:$('dataAccount')?.value||'',page:50});await load();toast(`Impor selesai (${res.pages||0} hal): ${res.imported||0} baru, ${res.skipped||0} sudah ada`)});
if($('viewAllHistory'))$('viewAllHistory').onclick=()=>switchTab('history');
if($('reloadHistoryPage'))$('reloadHistoryPage').onclick=()=>run($('reloadHistoryPage'),async()=>{await load();toast('Riwayat diperbarui')});
if($('recentHistoryList'))$('recentHistoryList').onclick=e=>{const b=e.target.closest('[data-order]');const o=b&&orders.find(x=>x.id===b.dataset.order);if(o)openOrder(o)};
if($('ordersPrev'))$('ordersPrev').onclick=()=>{if(ordersPage>0){ordersPage--;renderHistory()}};
if($('ordersNext'))$('ordersNext').onclick=()=>{ordersPage++;renderHistory()};
if($('historyFilterPills'))$('historyFilterPills').onclick=e=>{const btn=e.target.closest('[data-status-filter]');if(!btn)return;historyStatusFilter=btn.dataset.statusFilter;ordersPage=0;$('historyFilterPills').querySelectorAll('[data-status-filter]').forEach(b=>b.classList.toggle('active',b===btn));renderHistory()};
$('orderSettingsForm').onsubmit=e=>{e.preventDefault();run(e.submitter,async()=>{const delay=$('accountDelaySeconds')?Number($('accountDelaySeconds').value||0):0;await api('/order/settings',{holdFailedOrders:$('holdFailedOrders').value==='true',accountDelaySeconds:delay});await refreshHistory();toast('Pengaturan transaksi disimpan')})};
