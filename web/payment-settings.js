'use strict';

async function loadPaymentSettings(){
  const config=await api('/integration/settings');
  $('paymentAccount').innerHTML='<option value="">Ikuti akun masing-masing order</option>'+accounts.map(a=>`<option value="${esc(a.username)}">${esc(a.username)} · ${esc(labels[a.status]||a.status)}</option>`).join('');
  if(config.paymentUsername&&!accounts.some(a=>a.username===config.paymentUsername)){
    const option=document.createElement('option');option.value=config.paymentUsername;option.textContent=config.paymentUsername+' · akun tidak tersedia';$('paymentAccount').append(option);
  }
  $('paymentAccount').value=config.paymentUsername||'';
  $('paymentAccountStatus').textContent=config.paymentUsername?'Tersimpan: '+config.paymentUsername+' · dipakai untuk order H2H baru.':'Belum ada akun tetap. H2H mengikuti username pada request.';
}
$('paymentAccountForm').onsubmit=e=>{e.preventDefault();run($('savePaymentAccount'),async()=>{
  const selected=$('paymentAccount').value;
  await api('/integration/account',{username:selected});
  if(selected&&accounts.some(a=>a.username===selected)){
    $('account').value=selected;savePurchasePreferences();invalidateMeter();resetWallet();methodHint();
  }
  await loadPaymentSettings();
  toast('Akun pembayaran disimpan. Berlaku untuk order H2H baru.');
})};
