#!/usr/bin/env python3
"""GerbangData PLN SaaS proxy
- Serves liquid-glass SPA
- Session login (default password: changeme)
- Proxies to PLNMobile :8002
- Receives Pengendali webhooks at /webhook/pengendali
"""
from __future__ import annotations

import argparse
import hashlib
import hmac
import json
import re
import secrets
import sqlite3
import sys
import threading
import time
import urllib.error
import urllib.request
from http import HTTPStatus
from http.cookies import SimpleCookie
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, quote, urlsplit, urlunsplit

HERE = Path(__file__).resolve().parent
APP_DIR = HERE / "app"
DATA = HERE / "data"
AUTH_PATH = DATA / "auth.json"
SETTINGS_PATH = DATA / "settings.json"
DB_PATH = DATA / "saas.db"
CONSOLE_FALLBACK = HERE / "plnmobile-console.html"

DEFAULT_UPSTREAM = "http://127.0.0.1:8002"
HOST = "127.0.0.1"
PORT = 8787

HOP_BY_HOP = {
    "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
    "te", "trailers", "transfer-encoding", "upgrade", "content-encoding",
    "content-length",
}

SESSIONS: dict[str, dict] = {}
SESSIONS_LOCK = threading.Lock()
SESSION_TTL = 60 * 60 * 24 * 14  # 14 days


def _load_json(path: Path, default):
    if not path.exists():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(default, indent=2), encoding="utf-8")
        return dict(default) if isinstance(default, dict) else default
    return json.loads(path.read_text(encoding="utf-8"))


def _save_json(path: Path, obj):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(obj, indent=2, ensure_ascii=False), encoding="utf-8")


def hash_password(password: str, salt_hex: str, iters: int) -> str:
    return hashlib.pbkdf2_hmac(
        "sha256", password.encode("utf-8"), bytes.fromhex(salt_hex), iters
    ).hex()


def parse_trx_response(raw: str, is_check: bool) -> dict:
    """Turn PLNMobile's text response into a small, useful transaction result."""
    result = {"kind": "inquiry" if is_check or raw.lstrip().upper().startswith("CEK ") else "transaction", "success": False,
              "message": raw.strip(), "balance": None, "meter": None}
    match = re.search(r"\bsaldo\s*:\s*([\d.,]+)", raw, re.IGNORECASE)
    if match:
        try:
            result["balance"] = int(match.group(1).replace(".", "").replace(",", ""))
        except ValueError:
            pass
    obj = None
    stripped = raw.lstrip()
    if stripped.startswith("{"):
        try:
            obj = json.loads(stripped)
        except json.JSONDecodeError:
            pass
    if obj is None:
        start = raw.find("{")
        if start >= 0:
            try:
                obj, _ = json.JSONDecoder().raw_decode(raw[start:])
            except json.JSONDecodeError:
                pass
    if isinstance(obj, dict) and isinstance(obj.get("raw"), str) and obj["raw"] != raw:
        return parse_trx_response(obj["raw"], is_check)
    if isinstance(obj, dict):
        if obj.get("check") is True:
            result["kind"] = "inquiry"
        result["success"] = obj.get("status") is True or obj.get("success") is True
        result["message"] = str(obj.get("message") or ("Berhasil" if result["success"] else raw.strip()))
        meter = obj.get("data")
        if isinstance(meter, dict):
            result["meter"] = {
                "number": meter.get("meter_no") or meter.get("meter_id") or meter.get("number"),
                "customer": meter.get("name"),
                "power": meter.get("energy"),
                "type": meter.get("type"),
                "address": meter.get("address"),
            }
        result["upstream"] = obj
    else:
        result["success"] = bool(re.search(r"\bsukses\b|\bberhasil\b", raw, re.IGNORECASE)) and not bool(
            re.search(r"\bgagal\b|\berror\b", raw, re.IGNORECASE))
        keys = (
            "status", "created_at", "va", "service_type", "meter_id", "meter_no",
            "consumer_name", "name", "token", "kwh", "energy", "amount", "tagline",
            "payment_gateway", "tax", "discount", "total", "saldoWallet", "saldo",
        )
        pattern = r"(?<!\S)(" + "|".join(keys) + r")\s*:"
        matches = list(re.finditer(pattern, raw, re.IGNORECASE))
        if matches:
            fields = {
                match.group(1): raw[match.end():matches[i + 1].start() if i + 1 < len(matches) else len(raw)].strip()
                for i, match in enumerate(matches)
            }
            result["transaction"] = fields
            status = fields.get("status", "").lower()
            if status:
                result["success"] = status in ("lunas", "sukses", "berhasil", "paid")
            if fields.get("token"):
                result["message"] = "Pembayaran lunas. Token listrik tersedia." if result["success"] else "Respons transaksi diterima."
            elif status:
                result["message"] = "Status transaksi: " + fields["status"]
            power = re.search(r"(\d+)\s*VA\b", fields.get("energy", ""), re.IGNORECASE)
            result["meter"] = {
                "number": fields.get("meter_no") or fields.get("meter_id"),
                "customer": fields.get("consumer_name") or fields.get("name"),
                "power": int(power.group(1)) if power else None,
                "type": fields.get("service_type"),
            }
    return result


def ensure_db():
    DATA.mkdir(parents=True, exist_ok=True)
    con = sqlite3.connect(DB_PATH)
    con.execute(
        """
        CREATE TABLE IF NOT EXISTS webhook_events (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            received_at REAL NOT NULL,
            event TEXT,
            idtrx TEXT,
            username TEXT,
            type TEXT,
            kode_produk TEXT,
            tujuan TEXT,
            status TEXT,
            message TEXT,
            signature_ok INTEGER,
            headers TEXT,
            payload TEXT
        )
        """
    )
    con.execute(
        """
        CREATE TABLE IF NOT EXISTS trx_outbox (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            created_at REAL NOT NULL,
            idtrx TEXT UNIQUE,
            username TEXT,
            endpoint TEXT,
            request_url TEXT,
            response_code INTEGER,
            response_body TEXT
        )
        """
    )
    con.commit()
    con.close()


def db():
    con = sqlite3.connect(DB_PATH)
    con.row_factory = sqlite3.Row
    return con



PLN_CONFIG = Path(r"C:/Users/VCGamers/AppData/Local/Programs/PLNMobile/PLNMobile_config.json")


def read_pln_config() -> dict:
    try:
        if not PLN_CONFIG.exists():
            return {}
        return json.loads(PLN_CONFIG.read_text(encoding="utf-8"))
    except Exception:
        return {}


def pln_api_key() -> str:
    return str(read_pln_config().get("apiKey") or "")


def fetch_accounts() -> list:
    key = pln_api_key()
    if not key:
        return []
    url = Handler.upstream.rstrip("/") + "/getListAccounts?apiKey=" + quote(key)
    try:
        with urllib.request.urlopen(url, timeout=15) as resp:
            data = json.loads(resp.read().decode("utf-8", "replace"))
        if isinstance(data, list):
            return data
        if isinstance(data, dict) and isinstance(data.get("data"), list):
            return data["data"]
        return []
    except Exception:
        # fallback sqlite
        try:
            dbp = PLN_CONFIG.parent / "database.db"
            con = sqlite3.connect(str(dbp))
            rows = con.execute("SELECT username, loggedin FROM accounts ORDER BY id").fetchall()
            con.close()
            return [{"value": u, "label": u, "loggedin": bool(l)} for u, l in rows]
        except Exception:
            return []

ensure_db()
AUTH = _load_json(AUTH_PATH, {
    "salt": secrets.token_hex(16),
    "iters": 120000,
    "hash": "",
    "session_secret": secrets.token_hex(32),
})
SETTINGS = _load_json(SETTINGS_PATH, {
    "webhook_secret": secrets.token_hex(16),
    "webhook_path": "/webhook/pengendali",
    "default_username": "",
    "brand": "GerbangData PLN",
})
if not AUTH.get("hash"):
    AUTH["hash"] = hash_password("changeme", AUTH["salt"], AUTH["iters"])
    _save_json(AUTH_PATH, AUTH)


class Handler(BaseHTTPRequestHandler):
    upstream = DEFAULT_UPSTREAM
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        sys.stdout.write("[saas] " + (fmt % args) + "\n")
        sys.stdout.flush()

    def handle(self):
        try:
            super().handle()
        except (ConnectionResetError, BrokenPipeError, ConnectionAbortedError):
            pass

    def finish(self):
        try:
            super().finish()
        except (ConnectionResetError, BrokenPipeError, ConnectionAbortedError):
            pass

    # ---------- helpers ----------
    def _cors(self):
        origin = self.headers.get("Origin") or "*"
        self.send_header("Access-Control-Allow-Origin", origin)
        self.send_header("Access-Control-Allow-Credentials", "true")
        self.send_header("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, DELETE, OPTIONS")
        self.send_header("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Requested-With, X-Webhook-Event, X-Webhook-Signature")

    def _read_body(self) -> bytes:
        n = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(n) if n else b""

    def _json(self, code: int, obj, set_cookie: str | None = None):
        raw = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(raw)))
        self.send_header("Cache-Control", "no-store")
        if set_cookie:
            self.send_header("Set-Cookie", set_cookie)
        self._cors()
        self.end_headers()
        if not getattr(self, "_head_mode", False):
            self.wfile.write(raw)

    def _text(self, code: int, body: bytes, content_type: str):
        self.send_response(code)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self._cors()
        self.end_headers()
        if not getattr(self, "_head_mode", False):
            self.wfile.write(body)

    def _parse_cookies(self) -> dict:
        c = SimpleCookie()
        if "Cookie" in self.headers:
            c.load(self.headers.get("Cookie"))
        return {k: m.value for k, m in c.items()}

    def _session(self):
        sid = self._parse_cookies().get("gd_session")
        if not sid:
            return None
        with SESSIONS_LOCK:
            s = SESSIONS.get(sid)
            if not s:
                return None
            if s["exp"] < time.time():
                SESSIONS.pop(sid, None)
                return None
            s["exp"] = time.time() + SESSION_TTL
            return {"sid": sid, **s}

    def _require_auth(self):
        s = self._session()
        if not s:
            self._json(401, {"error": "unauthorized", "login": True})
            return None
        return s

    def _cookie(self, sid: str | None, clear: bool = False) -> str:
        if clear:
            return "gd_session=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0"
        return f"gd_session={sid}; Path=/; HttpOnly; SameSite=Lax; Max-Age={SESSION_TTL}"

    # ---------- routing ----------
    def do_OPTIONS(self):
        self.send_response(204)
        self._cors()
        self.send_header("Content-Length", "0")
        self.end_headers()

    def do_HEAD(self):
        self._head_mode = True
        try:
            self.do_GET()
        finally:
            self._head_mode = False

    def do_GET(self):
        parts = urlsplit(self.path)
        path = parts.path

        if path == "/health":
            self._json(200, {"ok": True, "upstream": self.upstream, "app": "gerbangdata-pln"})
            return

        if path in ("/", "/index.html", "/app", "/login"):
            self._serve_spa()
            return

        if path in ("/docs", "/docs/", "/docs/index.html"):
            self._serve_docs()
            return

        if path.startswith("/assets/"):
            self._serve_asset(path[len("/assets/"):])
            return

        if path == "/api/me":
            s = self._session()
            if not s:
                self._json(401, {"authenticated": False})
                return
            accounts = fetch_accounts()
            self._json(200, {
                "authenticated": True,
                "brand": SETTINGS.get("brand"),
                "username_default": SETTINGS.get("default_username") or (accounts[0].get("value") if accounts else ""),
                "accounts": accounts,
                "apiKey_configured": bool(pln_api_key()),
                "needs_account": not bool(SETTINGS.get("default_username")),
            })
            return

        if path == "/api/accounts":
            if not self._require_auth():
                return
            self._json(200, {"items": fetch_accounts(), "apiKey_configured": bool(pln_api_key())})
            return

        if path == "/api/settings":
            if not self._require_auth():
                return
            pub = {
                "brand": SETTINGS.get("brand"),
                "default_username": SETTINGS.get("default_username"),
                "webhook_path": SETTINGS.get("webhook_path"),
                "webhook_url_public": f"https://pln.gerbangdata.my.id{SETTINGS.get('webhook_path')}",
                "webhook_secret_set": bool(SETTINGS.get("webhook_secret")),
                "upstream": self.upstream,
                "apiKey_configured": bool(pln_api_key()),
                "accounts": fetch_accounts(),
                "default_check": bool(SETTINGS.get("default_check", True)),
                "kode_produk_list": SETTINGS.get("kode_produk_list") or ["20000","50000","100000","200000","500000","1000000"],
            }
            self._json(200, pub)
            return

        if path == "/api/idtrx":
            if not self._require_auth():
                return
            self._json(200, {"idtrx": str(int(time.time() * 1000))})
            return

        if path == "/api/webhooks":
            if not self._require_auth():
                return
            qs = parse_qs(parts.query)
            limit = min(int((qs.get("limit") or ["50"])[0]), 200)
            con = db()
            rows = con.execute(
                "SELECT id, received_at, event, idtrx, username, type, kode_produk, tujuan, status, message, signature_ok FROM webhook_events ORDER BY id DESC LIMIT ?",
                (limit,),
            ).fetchall()
            con.close()
            self._json(200, {"items": [dict(r) for r in rows]})
            return

        if path.startswith("/api/webhooks/") and path.endswith("/raw"):
            if not self._require_auth():
                return
            try:
                wid = int(path.split("/")[3])
            except Exception:
                self._json(400, {"error": "bad id"})
                return
            con = db()
            row = con.execute("SELECT * FROM webhook_events WHERE id=?", (wid,)).fetchone()
            con.close()
            if not row:
                self._json(404, {"error": "not found"})
                return
            self._json(200, dict(row))
            return

        if path == "/api/trx/recent":
            if not self._require_auth():
                return
            con = db()
            rows = con.execute(
                "SELECT id, created_at, idtrx, username, endpoint, request_url, response_code, response_body "
                "FROM trx_outbox WHERE endpoint IN ('/token', '/tukarPoin') ORDER BY id DESC LIMIT 100"
            ).fetchall()
            con.close()
            items = []
            for row in rows:
                is_check = parse_qs(urlsplit(row["request_url"] or "").query).get("check", [""])[0] == "1"
                result = parse_trx_response(row["response_body"] or "", is_check)
                if result["kind"] == "inquiry":
                    continue
                trx = result.get("transaction") or {}
                meter = result.get("meter") or {}
                items.append({
                    "id": row["id"], "created_at": row["created_at"], "idtrx": row["idtrx"],
                    "username": row["username"], "endpoint": row["endpoint"],
                    "response_code": row["response_code"], "success": result["success"],
                    "status": trx.get("status") or ("Berhasil" if result["success"] else "Gagal"),
                    "message": result["message"], "meter_no": meter.get("number"),
                    "customer": meter.get("customer"), "amount": trx.get("amount"),
                    "token": trx.get("token"), "kwh": trx.get("kwh"),
                    "payment_gateway": trx.get("payment_gateway"), "total": trx.get("total"),
                    "balance": result.get("balance"), "transaction": trx,
                })
                if len(items) >= 20:
                    break
            self._json(200, {"items": items})
            return

        # Authenticated API proxy to PLNMobile
        if path.startswith("/api/pln/") or path in (
            "/balance", "/history", "/token", "/tukarPoin", "/denomList", "/listVoucher",
            "/saldoPoin", "/produkReward", "/riwayatToken", "/historyDetail", "/downloadInvoice",
            "/add_account", "/add_account_otp", "/delete_account", "/command", "/getListAccounts",
            "/register", "/registerOtpVerify", "/registerOtpEmail", "/bilpay_verify_otp",
        ):
            if not self._require_auth():
                return
            # strip /api/pln prefix if used
            if path.startswith("/api/pln/"):
                self.path = path[len("/api/pln"):] + (("?" + parts.query) if parts.query else "")
            self._proxy()
            return

        # static spa fallback / unknown GET under app
        if path.startswith("/app/"):
            self._serve_spa()
            return

        self._json(404, {"error": "not_found", "path": path})

    def do_POST(self):
        parts = urlsplit(self.path)
        path = parts.path
        body = self._read_body()

        if path == SETTINGS.get("webhook_path", "/webhook/pengendali"):
            self._handle_webhook(body)
            return

        if path == "/api/login":
            try:
                data = json.loads(body.decode("utf-8") or "{}")
            except Exception:
                self._json(400, {"error": "invalid_json"})
                return
            pw = str(data.get("password") or "")
            expect = hash_password(pw, AUTH["salt"], AUTH["iters"])
            if not hmac.compare_digest(expect, AUTH["hash"]):
                time.sleep(0.35)
                self._json(401, {"error": "password_salah"})
                return
            sid = secrets.token_urlsafe(24)
            with SESSIONS_LOCK:
                SESSIONS[sid] = {"exp": time.time() + SESSION_TTL, "user": "admin"}
            self._json(200, {"ok": True}, set_cookie=self._cookie(sid))
            return

        if path == "/api/logout":
            sid = self._parse_cookies().get("gd_session")
            if sid:
                with SESSIONS_LOCK:
                    SESSIONS.pop(sid, None)
            self._json(200, {"ok": True}, set_cookie=self._cookie(None, clear=True))
            return

        if path == "/api/password":
            if not self._require_auth():
                return
            try:
                data = json.loads(body.decode("utf-8") or "{}")
            except Exception:
                self._json(400, {"error": "invalid_json"})
                return
            cur = str(data.get("current") or "")
            new = str(data.get("new") or "")
            if len(new) < 6:
                self._json(400, {"error": "password_baru_min_6"})
                return
            expect = hash_password(cur, AUTH["salt"], AUTH["iters"])
            if not hmac.compare_digest(expect, AUTH["hash"]):
                self._json(401, {"error": "password_lama_salah"})
                return
            AUTH["salt"] = secrets.token_hex(16)
            AUTH["hash"] = hash_password(new, AUTH["salt"], AUTH["iters"])
            _save_json(AUTH_PATH, AUTH)
            # kill other sessions
            with SESSIONS_LOCK:
                SESSIONS.clear()
            sid = secrets.token_urlsafe(24)
            with SESSIONS_LOCK:
                SESSIONS[sid] = {"exp": time.time() + SESSION_TTL, "user": "admin"}
            self._json(200, {"ok": True}, set_cookie=self._cookie(sid))
            return

        if path == "/api/settings":
            if not self._require_auth():
                return
            try:
                data = json.loads(body.decode("utf-8") or "{}")
            except Exception:
                self._json(400, {"error": "invalid_json"})
                return
            for k in ("brand", "default_username"):
                if k in data:
                    SETTINGS[k] = str(data[k])
            if "default_check" in data:
                SETTINGS["default_check"] = bool(data["default_check"])
            if isinstance(data.get("kode_produk_list"), list):
                SETTINGS["kode_produk_list"] = [str(x) for x in data["kode_produk_list"] if str(x).strip()]
            if data.get("rotate_webhook_secret"):
                SETTINGS["webhook_secret"] = secrets.token_hex(16)
            _save_json(SETTINGS_PATH, SETTINGS)
            self._json(200, {
                "ok": True,
                "webhook_secret": SETTINGS["webhook_secret"],
                "webhook_url_public": f"https://pln.gerbangdata.my.id{SETTINGS.get('webhook_path')}",
            })
            return

        if path == "/api/wire-webhook":
            if not self._require_auth():
                return
            # Point PLNMobile_config.json webhook to this SaaS (via public hostname if available)
            cfg_path = Path(r"C:/Users/VCGamers/AppData/Local/Programs/PLNMobile/PLNMobile_config.json")
            if not cfg_path.exists():
                self._json(404, {"error": "plnmobile_config_missing", "path": str(cfg_path)})
                return
            try:
                original = cfg_path.read_text(encoding="utf-8")
                cfg = json.loads(original)
            except Exception as e:
                self._json(500, {"error": "config_read_failed", "detail": str(e)})
                return
            bak = cfg_path.with_name(cfg_path.stem + "_backup_webhook.json")
            if not bak.exists():
                bak.write_text(original, encoding="utf-8")
            public = f"https://pln.gerbangdata.my.id{SETTINGS.get('webhook_path', '/webhook/pengendali')}"
            local = f"http://127.0.0.1:{PORT}{SETTINGS.get('webhook_path', '/webhook/pengendali')}"
            # Same-machine PLNMobile should hit localhost (faster, no tunnel dependency)
            cfg["webhookEnabled"] = True
            cfg["webhookUrl"] = local
            cfg["webhookMethod"] = "POST"
            cfg["webhookSecret"] = SETTINGS.get("webhook_secret") or ""
            cfg["webhookEvents"] = ["sukses", "gagal", "menunggu", "manual"]
            cfg_path.write_text(json.dumps(cfg, indent=2, ensure_ascii=False), encoding="utf-8")
            self._json(200, {
                "ok": True,
                "webhookUrl": cfg["webhookUrl"],
                "webhookSecret": cfg["webhookSecret"],
                "webhookEvents": cfg["webhookEvents"],
                "public_url_for_reference": public,
                "note": "Restart/reload PLNMobile jika UI app belum baca config baru. webhookUrl pakai localhost biar andal di mesin yang sama.",
            })
            return

        if path == "/api/trx/send":
            if not self._require_auth():
                return
            try:
                data = json.loads(body.decode("utf-8") or "{}")
            except Exception:
                self._json(400, {"error": "invalid_json"})
                return
            self._send_trx(data)
            return

        # authenticated proxy POST
        if path.startswith("/api/pln/"):
            if not self._require_auth():
                return
            self.path = path[len("/api/pln"):] + (("?" + parts.query) if parts.query else "")
            self._proxy(body=body)
            return

        self._json(404, {"error": "not_found"})

    def do_PUT(self):
        self.do_POST()

    def do_DELETE(self):
        if not self._require_auth():
            return
        parts = urlsplit(self.path)
        if parts.path.startswith("/api/pln/"):
            self.path = parts.path[len("/api/pln"):] + (("?" + parts.query) if parts.query else "")
            self._proxy(body=self._read_body())
            return
        self._json(404, {"error": "not_found"})

    # ---------- spa / assets ----------
    def _serve_docs(self):
        docs = APP_DIR / "docs.html"
        if not docs.exists():
            self._json(404, {"error": "docs_missing"})
            return
        self._text(200, docs.read_bytes(), "text/html; charset=utf-8")

    def _serve_spa(self):
        index = APP_DIR / "index.html"
        if not index.exists():
            # fallback old console
            if CONSOLE_FALLBACK.exists():
                data = CONSOLE_FALLBACK.read_bytes()
                self._text(200, data, "text/html; charset=utf-8")
                return
            self._json(500, {"error": "missing app/index.html"})
            return
        self._text(200, index.read_bytes(), "text/html; charset=utf-8")

    def _serve_asset(self, rel: str):
        safe = Path(rel).name
        f = APP_DIR / safe
        if not f.exists():
            self._json(404, {"error": "asset_missing"})
            return
        ctype = "application/octet-stream"
        if safe.endswith(".css"):
            ctype = "text/css; charset=utf-8"
        elif safe.endswith(".js"):
            ctype = "application/javascript; charset=utf-8"
        elif safe.endswith(".svg"):
            ctype = "image/svg+xml"
        self._text(200, f.read_bytes(), ctype)

    # ---------- webhook ----------
    def _handle_webhook(self, body: bytes):
        event = self.headers.get("X-Webhook-Event") or ""
        sig = self.headers.get("X-Webhook-Signature") or ""
        secret = SETTINGS.get("webhook_secret") or ""
        sig_ok = 0
        if secret and sig:
            digest = hmac.new(secret.encode("utf-8"), body, hashlib.sha256).hexdigest()
            # accept sha256=<hex> or raw hex
            given = sig.split("=", 1)[-1].strip()
            if hmac.compare_digest(digest, given):
                sig_ok = 1
        elif not secret:
            sig_ok = 1  # no secret configured → accept but mark ok

        payload = {}
        try:
            payload = json.loads(body.decode("utf-8") or "{}")
        except Exception:
            payload = {"raw": body.decode("utf-8", "replace")}

        if not event and isinstance(payload, dict):
            event = str(payload.get("event") or "")

        headers = {k: v for k, v in self.headers.items()}
        con = db()
        con.execute(
            """INSERT INTO webhook_events
               (received_at, event, idtrx, username, type, kode_produk, tujuan, status, message, signature_ok, headers, payload)
               VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)""",
            (
                time.time(),
                event,
                str(payload.get("idtrx") or ""),
                str(payload.get("username") or ""),
                str(payload.get("type") or ""),
                str(payload.get("kode_produk") or ""),
                str(payload.get("tujuan") or ""),
                str(payload.get("status") or ""),
                str(payload.get("message") or ""),
                sig_ok,
                json.dumps(headers, ensure_ascii=False),
                json.dumps(payload, ensure_ascii=False),
            ),
        )
        con.commit()
        con.close()
        self._json(200, {"ok": True, "signature_ok": bool(sig_ok)})

    # ---------- trx helper ----------
    def _send_trx(self, data: dict):
        endpoint = str(data.get("endpoint") or "/token")
        if not endpoint.startswith("/"):
            endpoint = "/" + endpoint
        api_key = str(data.get("apiKey") or pln_api_key() or "")
        username = str(data.get("username") or SETTINGS.get("default_username") or "")
        idtrx = str(data.get("idtrx") or str(int(time.time() * 1000)))
        if not api_key:
            self._json(400, {"error": "apiKey_missing", "hint": "apiKey tidak ketemu di PLNMobile_config.json"})
            return
        if not username:
            self._json(400, {"error": "pilih_akun", "hint": "Pilih akun PLN dulu"})
            return
        params = dict(data.get("params") or {})
        # Always prefer server-side apiKey; ignore empty client value
        params.update({"apiKey": api_key, "username": username, "idtrx": idtrx})
        if str(params.get("check") or "") in ("0", "false", "False"):
            params.pop("check", None)
        # build query
        from urllib.parse import urlencode
        q = urlencode({k: v for k, v in params.items() if v is not None and v != ""})
        target = self.upstream.rstrip("/") + endpoint + "?" + q
        try:
            req = urllib.request.Request(target, method="GET")
            with urllib.request.urlopen(req, timeout=120) as resp:
                raw = resp.read()
                code = resp.status
        except urllib.error.HTTPError as e:
            raw = e.read() or b""
            code = e.code
        except Exception as e:
            self._json(502, {"error": "upstream_failed", "detail": str(e), "idtrx": idtrx})
            return

        response_text = raw.decode("utf-8", "replace")
        is_check = str(params.get("check") or "") == "1"
        result = parse_trx_response(response_text, is_check)
        if endpoint in ("/balance", "/denomList"):
            result["kind"] = "information"
            result["success"] = 200 <= code < 300
            if result["success"] and result["message"] == response_text.strip():
                result["message"] = "Data berhasil diambil dari PLNMobile."
        safe_params = {k: ("[redacted]" if k.lower() in {"apikey", "paypin", "pin", "password"} else v)
                       for k, v in params.items()}
        safe_url = self.upstream.rstrip("/") + endpoint + "?" + urlencode(safe_params)
        con = db()
        con.execute(
            """INSERT OR REPLACE INTO trx_outbox
               (created_at, idtrx, username, endpoint, request_url, response_code, response_body)
               VALUES (?, ?, ?, ?, ?, ?, ?)""",
            (time.time(), idtrx, username, endpoint, safe_url, code, response_text[:20000]),
        )
        con.commit()
        con.close()
        self._json(200, {
            "ok": 200 <= code < 300 and result["success"],
            "idtrx": idtrx,
            "status": code,
            "result": result,
            "data": result.get("upstream") or {"raw": response_text},
        })

    # ---------- proxy ----------
    def _proxy(self, body: bytes | None = None):
        parts = urlsplit(self.path)
        target = self.upstream.rstrip("/") + urlunsplit(("", "", parts.path, parts.query, ""))

        # Auto-inject apiKey from PLNMobile config when caller omitted it
        if "apiKey=" not in (parts.query or ""):
            key = pln_api_key()
            if key:
                q = parts.query
                parts = parts._replace(query=(q + ("&" if q else "") + "apiKey=" + quote(key)))
                target = self.upstream.rstrip("/") + urlunsplit(("", "", parts.path, parts.query, ""))
        if body is None:
            length = int(self.headers.get("Content-Length") or 0)
            body = self.rfile.read(length) if length else None

        headers = {}
        for k, v in self.headers.items():
            lk = k.lower()
            if lk in HOP_BY_HOP or lk == "host" or lk == "cookie":
                continue
            headers[k] = v
        headers["Host"] = urlsplit(self.upstream).netloc
        headers.pop("Origin", None)
        headers.pop("origin", None)

        req = urllib.request.Request(target, data=body, headers=headers, method=self.command)
        try:
            with urllib.request.urlopen(req, timeout=120) as resp:
                data = resp.read()
                self.send_response(resp.status)
                for k, v in resp.headers.items():
                    if k.lower() in HOP_BY_HOP or k.lower().startswith("access-control-"):
                        continue
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(data)))
                self._cors()
                self.end_headers()
                if not getattr(self, "_head_mode", False):
                    self.wfile.write(data)
        except urllib.error.HTTPError as e:
            data = e.read() or b""
            self.send_response(e.code)
            for k, v in (e.headers or {}).items():
                if k.lower() in HOP_BY_HOP or k.lower().startswith("access-control-"):
                    continue
                self.send_header(k, v)
            self.send_header("Content-Length", str(len(data)))
            self._cors()
            self.end_headers()
            if not getattr(self, "_head_mode", False):
                self.wfile.write(data)
        except Exception as e:
            msg = json.dumps({
                "error": "proxy_upstream_failed",
                "detail": str(e),
                "upstream": target,
            }, ensure_ascii=False).encode("utf-8")
            self.send_response(502)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(msg)))
            self._cors()
            self.end_headers()
            if not getattr(self, "_head_mode", False):
                self.wfile.write(msg)


def main():
    global AUTH, SETTINGS
    AUTH = _load_json(AUTH_PATH, AUTH)
    SETTINGS = _load_json(SETTINGS_PATH, SETTINGS)
    ensure_db()

    ap = argparse.ArgumentParser(description="GerbangData PLN SaaS")
    ap.add_argument("--host", default=HOST)
    ap.add_argument("--port", type=int, default=PORT)
    ap.add_argument("--upstream", default=DEFAULT_UPSTREAM)
    args = ap.parse_args()

    Handler.upstream = args.upstream.rstrip("/")
    httpd = ThreadingHTTPServer((args.host, args.port), Handler)
    print("=" * 60)
    print(" GerbangData PLN SaaS")
    print(f" Local   : http://{args.host}:{args.port}/")
    print(f" Public  : https://pln.gerbangdata.my.id/")
    print(f" Upstream: {Handler.upstream}")
    print(f" Webhook : {SETTINGS.get('webhook_path')}")
    print(" Login default password: changeme  (ganti di Settings)")
    print("=" * 60)
    try:
        httpd.serve_forever()
    except KeyboardInterrupt:
        print("\nstop")
        httpd.server_close()


if __name__ == "__main__":
    main()
