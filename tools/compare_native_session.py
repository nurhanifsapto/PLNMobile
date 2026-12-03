"""Local read-only comparison. Output booleans/statuses only, never secrets."""
import ctypes
import json
import os
import re
import sqlite3
import sys
from datetime import datetime, timezone, timedelta
from pathlib import Path

class Blob(ctypes.Structure):
    _fields_ = [('size', ctypes.c_uint32), ('data', ctypes.POINTER(ctypes.c_ubyte))]

root = Path(__file__).resolve().parents[1]
encrypted = (root / 'data/go/state.enc').read_bytes()
buffer = (ctypes.c_ubyte * len(encrypted)).from_buffer_copy(encrypted)
source, output = Blob(len(encrypted), buffer), Blob()
if not ctypes.windll.crypt32.CryptUnprotectData(ctypes.byref(source), None, None, None, None, 1, ctypes.byref(output)):
    sys.exit('Vault unavailable')
try:
    state = json.loads(ctypes.string_at(output.data, output.size))
finally:
    ctypes.windll.kernel32.LocalFree(ctypes.cast(output.data, ctypes.c_void_p))
order = state['orders'][sys.argv[1]]
account = state['accounts'][order['username']]
for item in sorted(state['orders'].values(), key=lambda item: item.get('created', 0), reverse=True)[:8]:
    print('dashboard comparison:', json.dumps({
        'transactionNo': item.get('transactionNo'), 'accountEnding': item.get('username', '')[-4:],
        'sameAccount': item.get('username') == order['username'],
        'sameMeter': item.get('meter') == order['meter'],
        'method': item.get('method'), 'status': item.get('status'),
        'source': 'h2h' if item.get('refId') else 'dashboard',
    }))
native = Path(os.environ['LOCALAPPDATA']) / 'Programs/PLNMobile/database.db'
db = sqlite3.connect(native.as_uri() + '?mode=ro', uri=True)
db.row_factory = sqlite3.Row
row = db.execute('SELECT data FROM accounts WHERE username=?', (order['username'],)).fetchone()
if row:
    old = json.loads(row['data'])
    print('session comparison:', json.dumps({k + 'Matches': old.get(k) == account.get(k) for k in ['accessToken', 'refreshToken', 'plnMobileToken', 'deviceProfile']}))
else:
    print('account missing in native database')
for row in db.execute('SELECT * FROM trx WHERE is_cek=0 ORDER BY id DESC LIMIT 5'):
    answer = (row['jawaban'] or '').lower()
    fields = dict(re.findall(r'\b([a-z_]+):(.+?)(?=\s+[a-z_]+:|$)', answer))
    print('native transaction:', json.dumps({
        'id': row['id'], 'atWIB': datetime.fromtimestamp(row['request_time']/1000, timezone(timedelta(hours=7))).isoformat(),
        'status': row['status'], 'sameAccount': row['username'] == order['username'],
        'sameMeter': row['tujuan'] == order['meter'], 'sameAmount': str(row['kode_produk']) == str(order['amount']),
        'failureKeywords': [w for w in ['kadaluarsa', 'kedaluwarsa', 'expired', 'failed', 'gagal', 'saldo tidak cukup', 'unauthorized', 'otp'] if w in answer],
        'paymentPresent': bool(json.loads(row['payment'] or '{}')),
        'answerFieldNames': list(fields),
        'failureDetail': {k: re.sub(r'https?://\S+|[\w-]{20,}|\d+', '[redacted]', v)[:240] for k, v in fields.items() if k in ['message','msg','error','keterangan','ket','gagal'] and row['status'] != 'sukses'},
    }))
db.close()
