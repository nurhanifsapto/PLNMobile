'use strict';

let webhookSettings=null;
function webhookEventName(type){return ({'order.status_changed':'Status berubah','order.snapshot':'Status dikirim ulang','webhook.test':'Event tes'})[type]||type}
function webhookDeliveryList(items,compact=false){
  if(!items.length)return '<div class="webhook-empty">Belum ada pengiriman untuk '+(compact?'transaksi ini.':'webhook ini.')+'</div>';
  return items.map(item=>{
    const order=orders.find(o=>o.id===item.orderId);
    const label=order?.transactionNo||item.orderId||'Tes koneksi';
    const retry=item.status==='gagal'||item.status==='dicoba ulang';
    const logs=Array.isArray(item.deliveryLog)?item.deliveryLog:[];
    const history=logs.length?`<details class="delivery-details"><summary>Riwayat respons callback (${logs.length})</summary>${logs.map((attempt,index)=>`<div><b>#${index+1} · ${esc(date(attempt.at))} · ${attempt.httpStatus?`HTTP ${esc(attempt.httpStatus)}`:'Koneksi gagal'}</b>${attempt.response?`<code>${esc(attempt.response)}</code>`:''}${attempt.error?`<small>${esc(attempt.error)}</small>`:''}</div>`).join('')}</details>`:item.response?`<details class="delivery-details"><summary>Respons callback</summary><code>${esc(item.response)}</code></details>`:'';
    return `<div class="delivery-row"><div class="delivery-mark ${item.status==='terkirim'?'delivered':item.status==='gagal'?'failed':''}">${item.status==='terkirim'?'✓':item.status==='gagal'?'!':'↗'}</div><div class="delivery-main"><strong>${esc(webhookEventName(item.type))}</strong><span>${esc(label)} · ${esc(date(item.created))}</span>${item.error?`<small>${esc(item.error)}</small>`:''}${history}</div><div class="delivery-end"><span class="pill ${item.status==='terkirim'?'success':item.status==='gagal'?'unknown':''}">${esc(item.status)}</span><small>${item.httpStatus?`HTTP ${esc(item.httpStatus)} · `:''}${esc(item.attempts)} percobaan</small>${retry?`<button type="button" class="ghost small" data-retry-webhook="${esc(item.id)}">Coba lagi</button>`:''}</div></div>`;
  }).join('');
}
async function loadWebhooks(){
  const [settings,history]=await Promise.all([api('/webhook/settings'),api('/webhook/events')]);
  webhookSettings=settings;
  $('webhookURL').value=settings.url||'';
  $('webhookEnabled').checked=!!settings.enabled;
  $('webhookBadge').textContent=settings.enabled?'Aktif':'Belum aktif';
  $('webhookBadge').className='pill '+(settings.enabled?'success':'');
  $('webhookEvents').innerHTML=webhookDeliveryList(history.events||[]);
}
function showWebhookSecret(secret){
  if(!secret)return;
  $('webhookSecret').textContent=secret;
  $('webhookSecretBox').hidden=false;
}
async function loadOrderWebhooks(orderID){
  const target=$('orderWebhookEvents');
  if(!target)return;
  const [settings,history]=await Promise.all([api('/webhook/settings'),api('/webhook/events?'+new URLSearchParams({order:orderID}))]);
  if(currentOrder?.id!==orderID||!$('orderWebhookEvents'))return;
  webhookSettings=settings;
  target.innerHTML=webhookDeliveryList(history.events||[],true);
  $('replayOrderWebhook').disabled=!settings.enabled;
  $('replayOrderWebhook').title=settings.enabled?'Kirim snapshot status terbaru tanpa mengulang pembayaran':'Aktifkan webhook di menu Webhook dahulu';
}
$('webhookForm').onsubmit=e=>{e.preventDefault();run($('saveWebhook'),async()=>{
  const result=await api('/webhook/settings',{url:$('webhookURL').value.trim(),enabled:$('webhookEnabled').checked});
  showWebhookSecret(result.secret);
  await loadWebhooks();
  toast(result.enabled?'Webhook aktif. Event order berikutnya akan dikirim.':'Pengiriman webhook dijeda.');
})};
$('testWebhook').onclick=()=>run($('testWebhook'),async()=>{await api('/webhook/test',{});await loadWebhooks();toast('Event tes masuk antrean. Cek hasil di riwayat pengiriman.')});
$('rotateWebhookSecret').onclick=()=>run($('rotateWebhookSecret'),async()=>{const result=await api('/webhook/rotate',{});showWebhookSecret(result.secret);await loadWebhooks();toast('Secret baru dibuat. Webhook dijeda sampai kamu aktifkan lagi.')});
$('copyWebhookSecret').onclick=()=>run($('copyWebhookSecret'),async()=>{await navigator.clipboard.writeText($('webhookSecret').textContent);toast('Signing secret disalin')});
$('reloadWebhooks').onclick=()=>run($('reloadWebhooks'),loadWebhooks);
document.addEventListener('click',e=>{
  const retry=e.target.closest('[data-retry-webhook]');
  if(retry)run(retry,async()=>{await api('/webhook/retry',{eventId:retry.dataset.retryWebhook});if(!$('webhooks').hidden)await loadWebhooks();if(currentOrder&&$('orderDialog').open)await loadOrderWebhooks(currentOrder.id);toast('Pengiriman dicoba ulang.')});
  const replay=e.target.closest('#replayOrderWebhook');
  if(replay&&currentOrder)run(replay,async()=>{await api('/webhook/replay',{id:currentOrder.id});await loadOrderWebhooks(currentOrder.id);toast('Status transaksi masuk antrean webhook. Pembayaran tidak diulang.')});
});
setInterval(()=>{if(!csrf||document.hidden)return;if(!$('webhooks').hidden)loadWebhooks().catch(()=>{});else if($('orderDialog').open&&!$('webhookView')?.hidden&&currentOrder)loadOrderWebhooks(currentOrder.id).catch(()=>{})},10000);
