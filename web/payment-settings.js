'use strict';

async function loadPaymentSettings(){
  const config=await api('/integration/settings');
  $('paymentAccount').innerHTML='<option value="">Otomatis / ikuti akun order</option>'+accounts.map(a=>`<option value="${esc(a.username)}">${esc(a.username)} · ${esc(labels[a.status]||a.status)}</option>`).join('');
  if(config.paymentUsername&&!accounts.some(a=>a.username===config.paymentUsername)){
    const option=document.createElement('option');option.value=config.paymentUsername;option.textContent=config.paymentUsername+' · akun tidak tersedia';$('paymentAccount').append(option);
  }
  $('paymentAccount').value=config.paymentUsername||'';
  if($('accountFailover'))$('accountFailover').checked=!!config.accountFailover;
  const readyCount=accounts.filter(a=>a.status==='ready').length;
  const failoverNote=config.accountFailover?` Failover aktif (${readyCount} akun siap · pilih saldo/PayLater cukup).`:'';
  $('paymentAccountStatus').textContent=(config.paymentUsername?'Utama: '+config.paymentUsername+' · dipakai untuk order H2H baru.':'Belum ada akun tetap. '+(config.accountFailover?'Otomatis pilih akun siap (username request boleh kosong).':'H2H mengikuti username pada request.'))+failoverNote;
}
$('paymentAccountForm').onsubmit=e=>{e.preventDefault();run($('savePaymentAccount'),async()=>{
  const selected=$('paymentAccount').value;
  const failover=$('accountFailover')?$('accountFailover').checked:false;
  await api('/integration/account',{username:selected,accountFailover:failover});
  if(selected&&accounts.some(a=>a.username===selected)){
    $('account').value=selected;savePurchasePreferences();invalidateMeter();resetWallet();methodHint();
  }
  await loadPaymentSettings();
  toast(failover?'Akun pembayaran & failover multi-akun disimpan.':'Akun pembayaran disimpan. Berlaku untuk order H2H baru.');
})};
