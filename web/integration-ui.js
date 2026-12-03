'use strict';

async function loadIntegration(){
  const config=await api('/integration/settings');
  $('integrationEnabled').checked=!!config.enabled;
  $('integrationPayEnabled').checked=!!config.payEnabled;
  $('integrationAutoPayEnabled').checked=!!config.autoPayEnabled;
  $('integrationForceAlloPayLater').checked=!!config.forceAlloPayLater;
  $('integrationMaxTotal').value=String(config.maxTotal||0);
  $('integrationBadge').textContent=config.enabled?(config.payEnabled?'API & bayar aktif':'API aktif'):'Belum aktif';
  $('integrationBadge').className='pill '+(config.enabled?'success':'');
}
function showIntegrationCredentials(result){
  if(!result.apiKey||!result.secret)return;
  $('integrationKey').textContent=result.apiKey;
  $('integrationSecret').textContent=result.secret;
  $('integrationCredentialBox').hidden=false;
}
$('integrationForm').onsubmit=e=>{e.preventDefault();run($('saveIntegration'),async()=>{
  const autoPay=$('integrationAutoPayEnabled').checked;
  const result=await api('/integration/settings',{enabled:$('integrationEnabled').checked,payEnabled:$('integrationPayEnabled').checked,maxTotal:Number($('integrationMaxTotal').value)||0});
  showIntegrationCredentials(result);
  await api('/integration/allo-paylater',{enabled:$('integrationForceAlloPayLater').checked});
  await api('/integration/auto-pay',{enabled:autoPay});
  await loadIntegration();
  toast(result.enabled?(autoPay?'API aktif. Order H2H Allo baru dibayar otomatis.':'API aktif. Simpan key dan secret di backend web kamu.'):'API dijeda.');
})};
$('rotateIntegration').onclick=()=>run($('rotateIntegration'),async()=>{
  const result=await api('/integration/rotate',{});
  showIntegrationCredentials(result);
  await loadIntegration();
  toast('Key dan secret baru dibuat. API dijeda sampai diaktifkan lagi.');
});
$('copyIntegrationKey').onclick=()=>run($('copyIntegrationKey'),async()=>{await navigator.clipboard.writeText($('integrationKey').textContent);toast('API key disalin')});
$('copyIntegrationSecret').onclick=()=>run($('copyIntegrationSecret'),async()=>{await navigator.clipboard.writeText($('integrationSecret').textContent);toast('Signing secret disalin')});
