"""One-time migration. Secrets travel over stdin to DPAPI, never via files/logs."""
import base64
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import sys

root = Path(__file__).resolve().parents[1]
native = Path(os.environ['LOCALAPPDATA']) / 'Programs' / 'PLNMobile'
vault = root / 'data' / 'go' / 'state.enc'
if vault.exists():
    sys.exit('Vault sudah ada. Impor dibatalkan agar sesi baru tidak tertimpa.')
binary = (native / 'data' / 'app.so').read_bytes()
def constant(marker):
    start = binary.index(marker)
    encoded = re.match(rb'[A-Za-z0-9+/=]+', binary[start:]).group()
    return base64.b64decode(encoded).decode()
private = re.search(rb'-----BEGIN PRIVATE KEY-----\s+MIIExA[^\x00]+?-----END PRIVATE KEY-----', binary)
if not private:
    sys.exit('Konfigurasi gateway tidak ditemukan; binary mungkin berbeda versi.')
state = dict(version=1, admin=json.loads((root/'data'/'auth.json').read_text()),
             prefix=constant(b'OW5UVX'), key=constant(b'TlJhTmw2'),
             alloKey=private.group().decode(), accounts={}, sessions={}, orders={})
db = sqlite3.connect(f'{(native/"database.db").as_uri()}?mode=ro', uri=True)
db.row_factory = sqlite3.Row
for row in db.execute('SELECT username,data FROM accounts'):
    try:
        old = json.loads(row['data'])
    except (ValueError, TypeError):
        continue
    if not isinstance(old, dict):
        continue
    a = {k: old.get(k) for k in ('accessToken','refreshToken','accessTokenExpiresAt',
         'refreshTokenExpiresAt','plnMobileToken','deviceProfile')}
    for field in ('accessTokenExpiresAt','refreshTokenExpiresAt'):
        a[field] = int(a[field] or 0)
    a.update(username=row['username'],autoRefresh=True,
             status='ready' if a['refreshToken'] else 'needs_login')
    state['accounts'][row['username']] = a
for row in db.execute('SELECT * FROM trx ORDER BY id DESC LIMIT 500'):
    if row['is_cek']:
        continue
    receipt = {}
    try:
        history = json.loads(row['history'] or '{}')
        receipt = history.get('data', {}) if isinstance(history, dict) else {}
    except (ValueError, TypeError):
        pass
    answer = row['jawaban'] or ''
    match = re.search(r'\btoken:((?:\d{4} ?){5})', answer)
    if match:
        receipt['token'] = match.group(1).strip()
    fields = re.findall(r'\b([A-Za-z_]+):(.+?)(?=\s+[A-Za-z_]+:|$)', answer)
    for key,value in fields:
        if key in ('kwh','energy','amount','total','tax','discount','created_at','consumer_name','meter_no','payment_gateway'):
            receipt.setdefault(key,value)
    try:
        amount = int(row['kode_produk'])
    except (ValueError, TypeError):
        amount = 0
    order_id = 'import-'+str(row['id'])
    created = 0
    try:
        from datetime import datetime
        created = int(datetime.fromisoformat(str(row['request_time'])).timestamp()*1000)
    except (ValueError, TypeError):
        pass
    state['orders'][order_id] = dict(id=order_id,username=row['username'],meter=row['tujuan'],
        amount=amount,method='ALLOWALLET',created=created,updated=created,
        status='success' if receipt.get('token') else 'imported',
        message='Diimpor dari riwayat PLNMobile',total=amount,receipt=receipt,meterData={})
db.close()
payload = json.dumps(state,ensure_ascii=False).encode()
result = subprocess.run([str(root/'pln-web.exe'),'import','--vault',str(vault)],
                        input=payload, cwd=root, check=False)
sys.exit(result.returncode)
