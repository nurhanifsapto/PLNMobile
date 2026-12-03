'use strict';

let plnPage=0,plnItems=[],plnSelected=null,plnLoadedFor='',savedMetersPayload=null,gatewayPayload=null,meterSort='az',gatewaySort='active_first';
const plnObject=v=>v&&typeof v==='object'&&!Array.isArray(v)?v:{};
function plnArray(payload,keys){
  const roots=[payload,payload?.data,payload?.data?.data,payload?.data?.result,payload?.result].filter(Boolean);
  for(const root of roots){
    if(Array.isArray(root))return root;
    for(const key of keys)if(Array.isArray(root[key]))return root[key];
  }
  return [];
}
function plnValue(item,...keys){for(const key of keys){const value=item?.[key]??item?.data?.[key]??item?.transactionDetails?.[key];if(value!==null&&value!==undefined&&value!==''&&typeof value!=='object')return value}return ''}
function plnHash(item){return String(plnValue(item,'hash','inquiryHash','transactionHash','transaction_hash')||'')}
function plnTime(value){const n=Number(value);if(Number.isFinite(n)&&n>0)return date(n<1e11?n*1000:n);const t=Date.parse(String(value||''));return Number.isFinite(t)?date(t):String(value||'—')}
function renderPLNAccounts(){
  const selected=$('dataAccount').value||$('account').value;
  $('dataAccount').innerHTML=accounts.length?accounts.map(a=>`<option value="${esc(a.username)}">${esc(a.username)} · ${esc(labels[a.status]||a.status)}</option>`).join(''):'<option value="">Sambungkan akun dulu</option>';
  if(accounts.some(a=>a.username===selected))$('dataAccount').value=selected;
  if(plnLoadedFor&&plnLoadedFor!==$('dataAccount').value){plnLoadedFor='';$('savedMeters').innerHTML='<p class="hint">Klik Perbarui data untuk memuat meter.</p>';$('plnHistoryList').innerHTML='<p class="hint">Klik Muat riwayat untuk melihat transaksi.</p>';$('gatewayList').innerHTML='<p class="hint">Klik Cek metode untuk membaca daftar PLN.</p>'}
}
function renderSavedMeters(payload){
  if(payload!==undefined)savedMetersPayload=payload;
  const raw=plnArray(savedMetersPayload,['accounts','meters','items','list','content','data']);
  const items=raw.map(item=>({
    raw:item,
    meter:String(plnValue(item,'number','meter_id','meterId','meter_no','meterNo')||''),
    name:String(plnValue(item,'alias_name','aliasName','name','consumer_name')||'Meter PLN'),
    id:String(plnValue(item,'id','accountId','meterAccountId')||''),
    postpaid:/postpaid|pasca/i.test(String(item.meter_type||item.type||''))
  }));
  items.sort((a,b)=>{
    if(meterSort==='za')return b.name.localeCompare(a.name,'id',{sensitivity:'base'});
    if(meterSort==='num')return a.meter.localeCompare(b.meter,'id',{numeric:true});
    return a.name.localeCompare(b.name,'id',{sensitivity:'base'});
  });
  $('meterCount').textContent=String(items.length);
  $('savedMeters').innerHTML=items.length?items.map(({meter,name,id,postpaid})=>`<div class="pln-item"><div><strong>${esc(name)}</strong><small>${esc(meter||'Nomor belum tersedia')}</small></div><div class="pln-item-actions">${meter?`<button type="button" class="secondary small" data-use-meter="${esc(meter)}">Pakai</button>`:''}${postpaid&&meter?`<button type="button" class="secondary small" data-billing-meter="${esc(meter)}">Tagihan</button>`:''}${id?`<button type="button" class="ghost small" data-delete-meter="${esc(id)}" data-meter-label="${esc(meter||name)}">Hapus</button>`:''}</div></div>`).join(''):'<p class="hint">Belum ada meter tersimpan di akun ini.</p>';
}
async function refreshSavedMeters(){const username=$('dataAccount').value;if(!username)return;const payload=await api('/meter-accounts',{username});renderSavedMeters(payload)}
function renderGatewayList(payload){
  if(payload!==undefined)gatewayPayload=payload;
  const raw=plnArray(gatewayPayload,['paymentGateways','gateways','paymentMethods','items','list','content']);
  const groups=raw.map(item=>{
    const title=String(plnValue(item,'name','label','displayName','gatewayName','code','id')||'Metode pembayaran');
    const code=String(plnValue(item,'code','gatewayCode','paymentMethodCode')||'');
    let methods=Array.isArray(item.paymentMethods)?item.paymentMethods.slice():[];
    if(gatewaySort==='active_only')methods=methods.filter(m=>m.isActive===true);
    methods.sort((a,b)=>{
      const aAct=a.isActive===true?0:1,bAct=b.isActive===true?0:1;
      if(gatewaySort!=='az'&&aAct!==bAct)return aAct-bAct;
      return String(a.name||a.code||'').localeCompare(String(b.name||b.code||''),'id',{sensitivity:'base'});
    });
    return {title,code,methods,activeCount:methods.filter(m=>m.isActive===true).length};
  }).filter(g=>gatewaySort!=='active_only'||g.methods.length>0);
  if(gatewaySort==='active_first')groups.sort((a,b)=>(b.activeCount>0?1:0)-(a.activeCount>0?1:0)||a.title.localeCompare(b.title,'id',{sensitivity:'base'}));
  else if(gatewaySort==='az')groups.sort((a,b)=>a.title.localeCompare(b.title,'id',{sensitivity:'base'}));
  $('gatewayList').innerHTML=groups.length?groups.map(g=>`<details class="gateway-group"><summary class="gateway-summary"><span><strong>${esc(g.title)}</strong><small>${esc(g.code)}</small></span><span class="gateway-meta"><span class="pill ${g.activeCount>0?'ready':'muted'}">${g.activeCount}/${g.methods.length} aktif</span><span class="ms sm gateway-chevron">expand_more</span></span></summary><div class="gateway-body">${g.methods.map(method=>{const active=method.isActive===true,linked=method.isLinked===true;return `<div class="gateway-method"><span>${esc(method.name||method.code||'Metode')}</span><span class="pill ${active?'ready':'muted'}">${active?(linked?'Aktif · tertaut':'Aktif'):'Tidak aktif'}</span></div>`}).join('')}</div></details>`).join(''):'<p class="hint">Tidak ada metode yang cocok dengan filter ini.</p>';
}
if($('meterSortPills'))$('meterSortPills').onclick=e=>{const b=e.target.closest('[data-meter-sort]');if(!b)return;meterSort=b.dataset.meterSort;$('meterSortPills').querySelectorAll('[data-meter-sort]').forEach(x=>x.classList.toggle('active',x===b));if(savedMetersPayload)renderSavedMeters()};
if($('gatewaySortPills'))$('gatewaySortPills').onclick=e=>{const b=e.target.closest('[data-gw-sort]');if(!b)return;gatewaySort=b.dataset.gwSort;$('gatewaySortPills').querySelectorAll('[data-gw-sort]').forEach(x=>x.classList.toggle('active',x===b));if(gatewayPayload)renderGatewayList()};
function renderPostpaidBilling(payload){
  const data=plnObject(payload.data||payload);
  const bills=Array.isArray(data.billing_data)?data.billing_data:[];
  const summary=facts({'Pelanggan':data.consumer_name||data.name,'ID pelanggan':data.meter_id,'Tarif':data.energy_type,'Daya':data.energy?data.energy+' VA':''});
  const items=bills.map((value,index)=>{
    const bill=plnObject(value),period=bill.billing_date_for_human||bill.billing_date||`Periode ${index+1}`;
    const parsed=Number(bill.total),total=Number.isFinite(parsed)?money(parsed):String(bill.total||'—');
    return `<article class="billing-item"><div><strong>${esc(period)}</strong><small>${bill.kwh!=null?esc(bill.kwh)+' kWh':''}</small></div><b>${esc(total)}</b></article>`;
  }).join('');
  return `<h3>Tagihan pascabayar</h3>${summary}<div class="billing-list">${items||'<p class="hint">PLN tidak mengembalikan periode tagihan.</p>'}</div><details><summary>JSON dari PLN</summary><pre class="pln-json"></pre></details>`;
}
async function refreshPaymentGateways(){const username=$('dataAccount').value;if(!username)return;renderGatewayList(await api('/payment-gateways',{username}))}
function renderPLNHistory(payload){
  plnItems=plnArray(payload,['activities','transactions','history','histories','items','list','content','results']);
  $('historyPage').textContent=`Halaman ${plnPage+1}`;
  $('historyPrev').disabled=plnPage===0;
  $('historyNext').disabled=plnItems.length===0;
  $('plnHistoryList').innerHTML=plnItems.length?plnItems.map((item,index)=>{
    const title=plnValue(item,'productName','title','serviceName','product','description')||'Transaksi PLN';
    const status=plnValue(item,'status','paymentStatus','transactionStatus');
    const amount=plnValue(item,'totalAmount','total','amount','nominal');
    const when=plnValue(item,'createdAt','created_at','transactionDate','date','timestamp');
    const meter=plnValue(item,'meterId','customerId','number','meter_id');
    return `<button type="button" class="pln-item pln-history-item" data-pln-item="${index}"><span><strong>${esc(title)}</strong><small>${esc(meter||plnHash(item)||'Lihat detail')}</small></span><span class="pln-item-end"><b>${amount!==''?esc(money(amount)):''}</b><small>${esc(plnTime(when))}</small>${status?`<span class="pill">${esc(status)}</span>`:''}</span></button>`;
  }).join(''):'<p class="hint">Tidak ada transaksi PLN pada halaman ini.</p>';
  $('plnHistoryList').querySelectorAll('[data-pln-item]').forEach(button=>button.onclick=()=>openPLNDetail(plnItems[Number(button.dataset.plnItem)]).catch(err=>toast(err.message)));
}
async function refreshPLNHistory(){const username=$('dataAccount').value;if(!username)return;renderPLNHistory(await api('/pln-history',{username,page:plnPage}))}
function plnDetailFacts(item){
  const amount=plnValue(item,'amount','nominal'),total=plnValue(item,'totalAmount','total'),when=plnValue(item,'createdAt','created_at','transactionDate','date');
  const rows=[['Layanan',plnValue(item,'title','productName')],['Status',plnValue(item,'status','paymentStatus','transactionStatus')],['Nomor meter / pelanggan',plnValue(item,'meterId','customerId','number','meter_id')],['Nominal',amount!==''?money(amount):''],['Total',total!==''?money(total):''],['Waktu',when!==''?plnTime(when):''],['Hash',plnHash(item)]];
  return `<dl class="facts">${rows.filter(([,value])=>value!==''&&value!==null).map(([key,value])=>`<div class="fact"><dt>${esc(key)}</dt><dd>${esc(value)}</dd></div>`).join('')}</dl>`;
}
function plnInformationFacts(detail){
  const groups=Array.isArray(detail?.informations)?detail.informations:[];
  const rows=groups.flatMap(group=>Array.isArray(group?.data)?group.data:[]).filter(item=>item&&item.value!==null&&item.value!==undefined&&item.value!==''&&typeof item.value!=='object');
  const token=rows.find(item=>String(item.code||'').toLowerCase()==='token')?.value;
  const other=rows.filter(item=>String(item.code||'').toLowerCase()!=='token');
  return `${token?`<div class="token-box"><span class="token-label">TOKEN LISTRIK</span><div class="token-number">${esc(token)}</div><button type="button" class="secondary small" id="copyPLNToken">Salin token</button></div>`:''}<dl class="facts">${other.map(item=>`<div class="fact"><dt>${esc(item.label||item.name||fieldNames[item.code]||item.code||'Rincian')}</dt><dd>${esc(item.value)}</dd></div>`).join('')}</dl>`;
}
async function openPLNDetail(item){
  const username=$('dataAccount').value,hash=plnHash(item);
  plnSelected={username,hash,data:item};
  $('plnDetailTitle').textContent='Transaksi PLN';
  $('plnDetailBody').innerHTML=plnDetailFacts(item)+'<p class="hint">Memuat rincian dari PLN…</p>';
  $('downloadInvoice').hidden=!hash;
  $('plnDetailDialog').showModal();
  if(!hash){$('plnDetailBody').innerHTML=plnDetailFacts(item)+'<p class="hint">Hash transaksi belum tersedia untuk mengambil rincian.</p>';return}
  try{const detail=await api('/pln-history/detail',{username,hash});if(!plnSelected||plnSelected.hash!==hash)return;plnSelected.data=detail;const content=plnObject(detail.data||detail);$('plnDetailBody').innerHTML=plnDetailFacts({...item,...content})+plnInformationFacts(content)+'<details><summary>JSON dari PLN</summary><pre class="pln-json"></pre></details>';$('plnDetailBody').querySelector('pre').textContent=JSON.stringify(detail,null,2);if($('copyPLNToken'))$('copyPLNToken').onclick=()=>run($('copyPLNToken'),async()=>{const token=receiptData({receipt:content}).value('token');await navigator.clipboard.writeText(String(token));toast('Token disalin')})}catch(e){$('plnDetailBody').innerHTML=plnDetailFacts(item)+`<p class="notice">Rincian belum bisa dibaca: ${esc(e.message)}</p>`}
}
async function downloadPLNInvoice(){
  if(!plnSelected?.hash)return;
  const params=new URLSearchParams({username:plnSelected.username,hash:plnSelected.hash});
  const response=await fetch('/api/invoice?'+params,{credentials:'same-origin'});
  if(!response.ok){let message='Faktur belum tersedia';try{message=(await response.json()).error||message}catch{}throw new Error(message)}
  if(!response.headers.get('Content-Type')?.includes('application/pdf'))throw new Error('Respons faktur bukan PDF');
  const blob=await response.blob(),href=URL.createObjectURL(blob),link=document.createElement('a');
  link.href=href;link.download='faktur-pln.pdf';link.click();setTimeout(()=>URL.revokeObjectURL(href),60000);
}
async function loadPLNData(){const username=$('dataAccount').value;if(!username)return;plnLoadedFor=username;const results=await Promise.allSettled([refreshSavedMeters(),refreshPaymentGateways(),refreshPLNHistory()]);const failed=results.filter(r=>r.status==='rejected');if(failed.length)toast(failed.map(r=>r.reason?.message||'Data PLN gagal dimuat').join(' · '))}

document.querySelector('[data-tab="pln-data"]').addEventListener('click',()=>{if(plnLoadedFor!==$('dataAccount').value)loadPLNData().catch(e=>toast(e.message))});
$('dataAccount').onchange=()=>{plnPage=0;loadPLNData().catch(e=>toast(e.message))};
$('refreshPLNData').onclick=()=>run($('refreshPLNData'),loadPLNData);
$('refreshGateways').onclick=()=>run($('refreshGateways'),refreshPaymentGateways);
$('refreshPLNHistory').onclick=()=>run($('refreshPLNHistory'),async()=>{plnPage=0;await refreshPLNHistory()});
$('historyPrev').onclick=()=>run($('historyPrev'),async()=>{if(plnPage>0){plnPage--;await refreshPLNHistory()}});
$('historyNext').onclick=()=>run($('historyNext'),async()=>{plnPage++;try{await refreshPLNHistory()}catch(e){plnPage--;throw e}});
$('addMeterForm').onsubmit=e=>{e.preventDefault();run(e.submitter,async()=>{await api('/meter-accounts/add',{username:$('dataAccount').value,number:$('savedMeterNumber').value.trim(),name:$('savedMeterName').value.trim()});$('addMeterForm').reset();await refreshSavedMeters();toast('Meter tersimpan di akun PLN')})};
$('savedMeters').onclick=async e=>{const use=e.target.closest('[data-use-meter]');if(use){$('account').value=$('dataAccount').value;savePurchasePreferences();resetWallet();methodHint();$('meter').value=use.dataset.useMeter;invalidateMeter();switchTab('history');$('checkMeter').click();return}const billing=e.target.closest('[data-billing-meter]');if(billing){run(billing,async()=>{const payload=await api('/meter-billing',{username:$('dataAccount').value,number:billing.dataset.billingMeter});plnSelected={data:payload};$('plnDetailTitle').textContent='Tagihan pascabayar';$('downloadInvoice').hidden=true;$('plnDetailBody').innerHTML=renderPostpaidBilling(payload);$('plnDetailBody').querySelector('pre').textContent=JSON.stringify(payload,null,2);$('plnDetailDialog').showModal()});return}const remove=e.target.closest('[data-delete-meter]');if(remove){const ok=typeof confirmModal==='function'?await confirmModal('Hapus meter tersimpan?',`Hapus meter ${remove.dataset.meterLabel} dari akun PLN?`,'Hapus meter',true):false;if(ok)run(remove,async()=>{await api('/meter-accounts/delete',{username:$('dataAccount').value,accountId:remove.dataset.deleteMeter});await refreshSavedMeters();toast('Meter dihapus dari akun PLN')})}};
$('closePLNDetail').onclick=()=>$('plnDetailDialog').close();
$('copyPLNJSON').onclick=()=>run($('copyPLNJSON'),async()=>{await navigator.clipboard.writeText(JSON.stringify(plnSelected?.data||{},null,2));toast('JSON disalin')});
$('downloadInvoice').onclick=()=>run($('downloadInvoice'),downloadPLNInvoice);
