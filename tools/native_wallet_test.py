"""User-authorized PLNMobile test: one Rp20,000 wallet order, no retries."""
import json
import os
import re
import sqlite3
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

METER = '537116256707'
AMOUNT = '20000'
native = Path(os.environ['LOCALAPPDATA']) / 'Programs/PLNMobile'
mode, reference = sys.argv[1:3]
if mode not in ('check', 'pay', 'status') or not re.fullmatch(r'codex-native-[a-z0-9-]+', reference):
    sys.exit('Invalid test mode or reference')
db = sqlite3.connect((native / 'database.db').as_uri() + '?mode=ro', uri=True)
db.row_factory = sqlite3.Row
row = db.execute('SELECT username FROM trx WHERE tujuan=? ORDER BY id DESC LIMIT 1', (METER,)).fetchone()
if not row:
    sys.exit('No matching native account; explicit account required')
username = row['username']

def report():
    rows = db.execute('SELECT id,status,is_cek,request,payment,history,jawaban FROM trx WHERE tujuan=? ORDER BY id DESC LIMIT 4', (METER,)).fetchall()
    for item in rows:
        if reference not in (item['request'] or '') and reference not in (item['jawaban'] or ''):
            continue
        raw = item['jawaban'] or ''
        safe = re.sub(r'https?://\S+|[\w-]{20,}|\d+', '[redacted]', raw)
        safe = safe.replace(username, '[account]')
        print(json.dumps({'nativeId':item['id'], 'status':item['status'], 'checkOnly':bool(item['is_cek']), 'tokenPresent':bool(re.search(r'\btoken:((?:\d{4} ?){5})', raw, re.I)), 'failureDetail':safe[:420] if item['status']=='gagal' else None}))

if mode == 'status':
    report()
    db.close()
    sys.exit(0)

# Prevent accidental replay, including after a client timeout.
for item in db.execute('SELECT request,jawaban FROM trx'):
    if reference in (item['request'] or '') or reference in (item['jawaban'] or ''):
        sys.exit('Reference already exists; use status, never resend')
if mode == 'pay':
    busy = db.execute("SELECT COUNT(*) FROM trx WHERE username=? AND tujuan=? AND is_cek=0 AND status NOT IN ('gagal','sukses')", (username,METER)).fetchone()[0]
    if busy:
        sys.exit('Unresolved native order exists; payment not sent')

config = json.loads((native / 'PLNMobile_config.json').read_text(encoding='utf-8'))
key = config.get('apiKey')
if not key:
    sys.exit('Native API key unavailable')
params = {'apiKey':key, 'username':username, 'idtrx':reference, 'tujuan':METER, 'kode_produk':AMOUNT, 'payMethod':'ALLOWALLET'}
if mode == 'check':
    params['check'] = '1'
class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None
client = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
try:
    with client.open('http://127.0.0.1:8002/token?' + urllib.parse.urlencode(params), timeout=50) as response:
        raw = response.read(1024*1024).decode('utf-8','replace')
        check_valid = 'meter valid' in raw.lower()
        token_present = bool(re.search(r'\btoken:((?:\d{4} ?){5})', raw, re.I))
        print(json.dumps({'httpStatus':response.status,'checkOnly':mode=='check','meterValid':check_valid,'tokenPresent':token_present,'responseType':'json' if raw.lstrip().startswith('{') else 'text'}))
except urllib.error.HTTPError as error:
    print(json.dumps({'httpStatus':error.code,'response':'Native API rejected request; no retry'}))
except Exception:
    print(json.dumps({'response':'No confirmed response; inspect native history, never resend'}))
report()
db.close()
