"""Read-only native payment comparison; emits field shapes, never credentials."""
import json
import os
import sqlite3
from pathlib import Path

native = Path(os.environ['LOCALAPPDATA']) / 'Programs' / 'PLNMobile'
db = sqlite3.connect((native / 'database.db').as_uri() + '?mode=ro', uri=True)
db.row_factory = sqlite3.Row

def shape(value, depth=0):
    if depth > 4:
        return type(value).__name__
    if isinstance(value, dict):
        return {k: shape(v, depth + 1) for k, v in value.items()}
    if isinstance(value, list):
        return [shape(value[0], depth + 1)] if value else []
    if isinstance(value, str):
        try:
            decoded = json.loads(value)
            if isinstance(decoded, (dict, list)):
                return shape(decoded, depth + 1)
        except (ValueError, TypeError):
            pass
    return type(value).__name__

print('trx columns:', [r['name'] for r in db.execute('PRAGMA table_info(trx)')])
rows = list(db.execute('SELECT * FROM trx WHERE is_cek=0 ORDER BY id DESC LIMIT 5'))
for row in rows:
    print('transaction:', json.dumps({k: row[k] for k in ('id', 'request_time', 'status') if k in row.keys()}))
    print('field shapes:', json.dumps({k: shape(row[k]) for k in row.keys() if k not in ('username', 'tujuan', 'jawaban', 'request', 'request_url')}, ensure_ascii=True))
for row in db.execute('SELECT data FROM accounts'):
    try:
        data = json.loads(row['data'])
        jar = data.get('jar')
        print('account session:', json.dumps({'jarShape': shape(jar), 'jarPresent': bool(jar), 'deviceKeys': list((data.get('deviceProfile') or {}).keys())}))
    except (ValueError, TypeError, AttributeError):
        pass
db.close()
