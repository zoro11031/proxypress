#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Serves proxy-press.html and relays MPC Autofill searches to mpcfill.com.

mpcfill.com only accepts browser requests from its own site, so the page sends
searches here and this script forwards them. Images load directly from the
MPC Autofill CDN and do not pass through this script. Scryfall card data and
mana symbols are fetched through here too and kept, so repeat lookups are local.

Usage: python3 proxy-press-server.py [port]   (default 8642)

Environment:
  HOST        interface to listen on (default 127.0.0.1)
  PORT        port (default 8642)
  PASSWORD    show a sign-in page that asks for this password (optional)
  ASSETS      folder of fonts/ and frames/<set>/ served to signed-in users (default ./assets)
  BASIC_AUTH  "user:password" for a browser login prompt instead (optional)
  NO_BROWSER  set to 1 to skip opening a browser on start
  CACHE       folder for cached Scryfall card data (default ./cache)
  PUBLIC_URL  public origin for share links, e.g. https://proxy.example.com
  TRUST_PROXY reverse proxy trust config: empty (default, ignore proxy headers),
              "1"/"private", "cloudflare", or comma-separated proxy IPs/CIDRs
  SHARE_STORAGE_MB  total stored share artwork budget (default 20480)
  SHARE_DECK_MB  artwork budget per shared deck (default 1024)
  ACCOUNT_STORAGE_MB  stored artwork budget per user account (default 2048)
  RATE_LIMIT_ENABLED  set to 0 to disable built-in DDoS/rate limiting (default 1)
  RATE_LIMIT_RPM      max general requests/min per IP (default 600)
  RATE_LIMIT_API_RPM  max API/relay requests/min per IP (default 180)
  RATE_LIMIT_AUTH_RPM max auth requests/min per IP (default 40)
  RATE_LIMIT_GLOBAL_RPM max total requests/min across all IPs (default 3000)
  RATE_LIMIT_MAX_CONNS max concurrent sockets per non-proxy IP (default 16)
  DDOS_BAN_SECONDS    temporary IP ban duration after repeated 429s (default 300)
"""
import base64
import collections
import contextlib
import hashlib
import hmac
import html
import http.server
import ipaddress
import json
import os
import re
import secrets
import signal
import socket
import sqlite3
import sys
import threading
import time
import unicodedata
import urllib.error
import urllib.parse
import urllib.request
import webbrowser

APP_DIR = os.path.dirname(os.path.abspath(__file__))
PAGE = os.path.join(APP_DIR, "proxy-press.html")
OG_IMAGE = os.path.join(APP_DIR, "og.png")
OG_DESCRIPTION = "Turn a decklist into print-ready Magic proxies. Print at home with bleed and cut guides, or order from MakePlayingCards."
UPSTREAM = "https://mpcfill.com/"
ALLOWED = {"2/editorSearch/", "2/cards/", "2/sources/", "2/cardbacks/", "2/languages/", "2/DFCPairs/"}
MAX_BODY = 256 * 1024
MAX_UPSTREAM = 20 * 1024 * 1024
MAX_CONNECTIONS = max(8, int(os.environ.get("MAX_CONNECTIONS", 64)))
MAX_CONNS_PER_IP = max(1, int(os.environ.get("RATE_LIMIT_MAX_CONNS", 16)))
MAX_FAILURE_IPS = 4096
MAX_RATE_IPS = 8192
MAX_URI_LEN = 4096
MAX_HEADERS = 64
MAX_REQUESTS_PER_CONN = 100
SOCKET_TIMEOUT = max(2, int(os.environ.get("SOCKET_TIMEOUT", 15)))
BODY_READ_TIMEOUT = max(2, int(os.environ.get("BODY_READ_TIMEOUT", 30)))
RATE_LIMIT_ENABLED = os.environ.get("RATE_LIMIT_ENABLED", "1").strip().lower() not in ("0", "false", "no", "off")
RATE_LIMIT_RPM = max(1, int(os.environ.get("RATE_LIMIT_RPM", 600)))
RATE_LIMIT_API_RPM = max(1, int(os.environ.get("RATE_LIMIT_API_RPM", 180)))
RATE_LIMIT_AUTH_RPM = max(1, int(os.environ.get("RATE_LIMIT_AUTH_RPM", 40)))
RATE_LIMIT_GLOBAL_RPM = max(1, int(os.environ.get("RATE_LIMIT_GLOBAL_RPM", 3000)))
DDOS_BAN_SECONDS = max(0, int(os.environ.get("DDOS_BAN_SECONDS", 300)))
DDOS_BAN_STRIKES = max(1, int(os.environ.get("DDOS_BAN_STRIKES", 10)))
SESSION_DAYS = 30
PORT = int(os.environ.get("PORT", 8642))
HOST = os.environ.get("HOST", "127.0.0.1")
AUTH = os.environ.get("BASIC_AUTH", "")
PASSWORD = os.environ.get("PASSWORD", "")
LOCAL_HOSTS = ("127.0.0.1", "localhost", "::1")
COOKIE = "pp_session"
ACCOUNT_COOKIE = "pp_account"
ACCOUNT_REMEMBER_DAYS = 30
ACCOUNT_SESSION_HOURS = 24
ACCOUNT_MAX_SESSIONS_PER_USER = 32
ACCOUNT_MAX_USERS = 10000
ACCOUNT_PBKDF2_ITERS = 310000
ACCOUNT_MAX_STATE_BYTES = 16 * 1024 * 1024
ACCOUNT_STORAGE_BYTES = max(1, int(os.environ.get("ACCOUNT_STORAGE_MB", 2048))) * 1048576
ACCOUNT_ASSET_MIMES = {
    "image/png", "image/jpeg", "image/gif", "image/bmp", "image/webp", "image/avif", "image/svg+xml",
    "font/ttf", "font/otf", "font/woff", "font/woff2",
    "application/octet-stream", "application/x-font-ttf", "application/x-font-otf",
    "application/font-woff", "application/font-woff2", "application/vnd.ms-fontobject",
}
ASSETS = os.path.realpath(os.environ.get("ASSETS") or os.path.join(APP_DIR, "assets"))
JSPDF_ASSET = "vendor/jspdf.umd.min.js"
ASSET_TYPES = {".ttf": "font/ttf", ".otf": "font/otf", ".woff": "font/woff", ".woff2": "font/woff2",
               ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".svg": "image/svg+xml",
               # Silhouette Studio base documents and their offset manifest, for
               # the .studio3 cut export. Both are read-only data under ASSETS.
               ".studio3": "application/octet-stream", ".json": "application/json",
               ".js": "application/javascript; charset=utf-8",
               "": "text/plain; charset=utf-8"}


def _parse_trusted_proxies(raw):
    trust_private, trust_cf, networks = False, False, []
    for part in (raw or "").split(","):
        tok = part.strip().lower()
        if not tok:
            continue
        if tok in ("1", "true", "yes", "private"):
            trust_private = True
        elif tok in ("cloudflare", "cf"):
            trust_private = True
            trust_cf = True
        else:
            try:
                networks.append(ipaddress.ip_network(tok, strict=False))
            except ValueError:
                pass
    return trust_private, trust_cf, tuple(networks)


TRUST_PROXY = os.environ.get("TRUST_PROXY", "").strip()
TRUST_PRIVATE_PROXIES, TRUST_CF_PROXY, TRUSTED_PROXY_NETS = _parse_trusted_proxies(TRUST_PROXY)


_PRIVATE_PROXY_NETS = tuple(ipaddress.ip_network(n) for n in (
    "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "::1/128", "fc00::/7",
))


def _is_trusted_proxy_ip(ip_str):
    if not (TRUST_PRIVATE_PROXIES or TRUSTED_PROXY_NETS):
        return False
    try:
        addr = ipaddress.ip_address(ip_str)
    except ValueError:
        return False
    if TRUST_PRIVATE_PROXIES and any(addr in net for net in _PRIVATE_PROXY_NETS):
        return True
    return any(addr in net for net in TRUSTED_PROXY_NETS)


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise urllib.error.HTTPError(req.full_url, code, "Redirects are not allowed", headers, fp)


_DEFAULT_URLOPEN = urllib.request.urlopen
_NO_REDIRECT_OPENER = urllib.request.build_opener(_NoRedirectHandler())


def _urlopen(req, timeout=30):
    if urllib.request.urlopen is not _DEFAULT_URLOPEN:
        return urllib.request.urlopen(req, timeout=timeout)
    return _NO_REDIRECT_OPENER.open(req, timeout=timeout)


def _read_upstream(resp, limit=MAX_UPSTREAM):
    data = resp.read(limit + 1)
    if len(data) > limit:
        raise ValueError("Response too large")
    return data


def _etag_matches(inm, etag):
    if not inm or not etag:
        return False
    target = etag[2:] if etag.startswith("W/") else etag
    for part in inm.split(","):
        cand = part.strip()
        if cand == "*":
            return True
        if cand.startswith("W/"):
            cand = cand[2:]
        if cand == target:
            return True
    return False


def is_bundled_asset(rel):
    if ".." in rel.split("/"):
        return False
    return rel == JSPDF_ASSET or bool(re.fullmatch(r"studio3/(?:borderless/)?[^/]+\.(?:json|studio3)|vendor/fonts/[^/]+\.woff2", rel))


manifest_cache, manifest_lock = [None, None, None], threading.Lock()


def _manifest_signature(font_dir, frame_dir):
    sig = []
    for d in (font_dir, frame_dir):
        try:
            st = os.stat(d)
            sig.append((d, st.st_mtime_ns))
        except OSError:
            sig.append((d, 0))
    if os.path.isdir(frame_dir):
        try:
            for name in sorted(os.listdir(frame_dir)):
                d = os.path.join(frame_dir, name)
                try:
                    st = os.stat(d)
                except OSError:
                    continue
                if os.path.isdir(d):
                    style_file = os.path.join(d, "style")
                    try:
                        smt = os.stat(style_file).st_mtime_ns
                    except OSError:
                        smt = 0
                    sig.append((name, st.st_mtime_ns, smt))
        except OSError:
            pass
    return tuple(sig)


def asset_manifest_data():
    font_dir, frame_dir = os.path.join(ASSETS, "fonts"), os.path.join(ASSETS, "frames")
    sig = _manifest_signature(font_dir, frame_dir)
    with manifest_lock:
        if manifest_cache[1] is not None and manifest_cache[0] == sig:
            return manifest_cache[1], manifest_cache[2]
    fonts, frames = [], []
    if os.path.isdir(font_dir):
        try:
            fonts = sorted(f for f in os.listdir(font_dir) if os.path.splitext(f)[1].lower() in (".ttf", ".otf", ".woff", ".woff2"))
        except OSError:
            pass
    if os.path.isdir(frame_dir):
        try:
            frame_names = sorted(os.listdir(frame_dir))
        except OSError:
            frame_names = []
        for name in frame_names:
            d = os.path.join(frame_dir, name)
            style_file = os.path.join(d, "style")
            if os.path.isfile(style_file):
                try:
                    files = sorted(f for f in os.listdir(d) if os.path.isfile(os.path.join(d, f)))
                except OSError:
                    files = []
                item = {"name": name, "files": files}
                try:
                    with open(style_file, "r", encoding="utf-8", errors="replace") as sf:
                        item["style"] = sf.read()
                except OSError:
                    pass
                frames.append(item)
    body = json.dumps({"fonts": fonts, "frames": frames}).encode()
    etag = f'"{hashlib.sha256(body).hexdigest()[:16]}"'
    with manifest_lock:
        manifest_cache[:] = [sig, body, etag]
    return body, etag


def asset_path(route):
    rel = urllib.parse.unquote(route[len("/assets/"):])
    if "\x00" in rel:
        return None, None
    roots = [os.path.join(APP_DIR, root) for root in ("runtime-assets", "assets")] if is_bundled_asset(rel) else [ASSETS]
    for root in roots:
        real_root = os.path.realpath(root)
        full = os.path.realpath(os.path.join(root, rel))
        if not full.startswith(real_root + os.sep) or not os.path.isfile(full):
            continue
        ext = os.path.splitext(full)[1].lower()
        if ext in ASSET_TYPES and (ext or os.path.basename(full) == "style"):
            return full, ASSET_TYPES[ext]
    return None, None


CACHE = os.environ.get("CACHE") or os.path.join(os.path.dirname(os.path.abspath(__file__)), "cache")
CARD_TTL, SEARCH_TTL, MPC_TTL, SYMBOL_TTL, DECK_TTL = 14 * 86400, 3 * 86400, 2 * 86400, 14 * 86400, 1800
MEM_CACHE_BYTES, DISK_CACHE_FILES = 48 * 1024 * 1024, 60000
sf_lock, sf_last, mem_cache, mem_size, mem_lock = threading.Lock(), [0.0], collections.OrderedDict(), [0], threading.Lock()
inflight_lock, inflight = threading.Lock(), {}
disk_pruned = [time.time()]
SHARE_BYTES = max(1, int(os.environ.get("SHARE_STORAGE_MB", 20480))) * 1048576
SHARE_DECK_BYTES = max(1, int(os.environ.get("SHARE_DECK_MB", 1024))) * 1048576
SHARE_TOKEN = r"[A-Za-z0-9_-]{32}"
share_lock = threading.Lock()
PUBLIC_URL = os.environ.get("PUBLIC_URL", "").strip().rstrip("/")


def validate_public_url(url):
    if not url:
        return None
    public = urllib.parse.urlsplit(url)
    if public.scheme not in ("http", "https") or not public.hostname or public.username or public.password or public.path or public.query or public.fragment:
        return "PUBLIC_URL must be an http(s) origin, such as https://proxy.example.com"
    if not re.fullmatch(r"[A-Za-z0-9.:-]+", public.hostname):
        return "PUBLIC_URL must have a valid domain or IP address"
    try:
        public.port
    except ValueError:
        return "PUBLIC_URL must have a valid port"
    return None


def _wait_sf_slot():
    with sf_lock:
        wait = 0.1 - (time.time() - sf_last[0])
        if wait > 0:
            time.sleep(wait)
        sf_last[0] = time.time()


def symbol(name):
    """Scryfall's symbol list and SVGs, fetched once and kept in the cache."""
    ckey = "sym:" + name
    hit = cache_get(ckey, SYMBOL_TTL)
    if hit is not None:
        return hit.encode()

    def _fetch():
        cached = cache_get(ckey, SYMBOL_TTL)
        if cached is not None:
            return cached.encode()
        body = fetch_symbol(name)
        cache_put(ckey, body.decode("utf-8", "replace"))
        return body

    return singleflight(ckey, _fetch)


def fetch_symbol(name):
    if name == "index.json":
        _wait_sf_slot()
        req = urllib.request.Request("https://api.scryfall.com/symbology", headers={"Accept": "application/json", "User-Agent": "ProxyPress/1.0"})
        with _urlopen(req, timeout=30) as r:
            data = json.loads(_read_upstream(r, MAX_UPSTREAM))
        body = json.dumps({s["symbol"]: "/sym/" + s["svg_uri"].rsplit("/", 1)[1].split("?")[0]
                           for s in data.get("data", []) if re.fullmatch(r"https://svgs\.scryfall\.io/card-symbols/[A-Z0-9]{1,12}\.svg(\?\d+)?", s.get("svg_uri") or "")}).encode()
    else:
        req = urllib.request.Request("https://svgs.scryfall.io/card-symbols/" + name, headers={"User-Agent": "ProxyPress/1.0"})
        with _urlopen(req, timeout=30) as r:
            body = _read_upstream(r, 256 * 1024)
        if b"<svg" not in body[:2048]:
            raise ValueError("not an svg")
    return body


_share_db_ready = False
_share_db_init_lock = threading.Lock()


@contextlib.contextmanager
def share_db():
    global _share_db_ready
    os.makedirs(CACHE, exist_ok=True)
    db_path = os.path.join(CACHE, "shares.sqlite3")
    is_new = not os.path.exists(db_path) or os.path.getsize(db_path) == 0
    db = sqlite3.connect(db_path, timeout=30)
    try:
        db.execute("PRAGMA foreign_keys=ON")
        db.execute("PRAGMA busy_timeout=5000")
        db.execute("PRAGMA temp_store=MEMORY")
        if not _share_db_ready:
            with _share_db_init_lock:
                if not _share_db_ready:
                    try:
                        if is_new:
                            db.execute("PRAGMA auto_vacuum=INCREMENTAL")
                        db.execute("PRAGMA journal_mode=WAL")
                    except sqlite3.Error:
                        pass
                    with db:
                        db.execute("CREATE TABLE IF NOT EXISTS shares (id TEXT PRIMARY KEY, created INTEGER NOT NULL, document TEXT, name TEXT)")
                        db.execute("CREATE TABLE IF NOT EXISTS share_images (hash TEXT PRIMARY KEY, mime TEXT NOT NULL, data BLOB NOT NULL, size INTEGER NOT NULL DEFAULT 0)")
                        db.execute("CREATE TABLE IF NOT EXISTS share_refs (share TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE, image TEXT NOT NULL REFERENCES share_images(hash), PRIMARY KEY(share,image))")
                        db.execute("CREATE TABLE IF NOT EXISTS instance_art (id INTEGER PRIMARY KEY, image TEXT NOT NULL REFERENCES share_images(hash), thumb TEXT REFERENCES share_images(hash), card TEXT NOT NULL, oracle TEXT NOT NULL, name TEXT NOT NULL, face TEXT NOT NULL, kind TEXT NOT NULL, search TEXT NOT NULL, bleed REAL NOT NULL, created INTEGER NOT NULL, UNIQUE(image,oracle,face))")
                        # Migrate existing databases created before size/name columns existed.
                        img_cols = {r[1] for r in db.execute("PRAGMA table_info(share_images)")}
                        if "size" not in img_cols:
                            db.execute("ALTER TABLE share_images ADD COLUMN size INTEGER NOT NULL DEFAULT 0")
                            db.execute("UPDATE share_images SET size=length(data) WHERE size=0 AND length(data)>0")
                        share_cols = {r[1] for r in db.execute("PRAGMA table_info(shares)")}
                        if "name" not in share_cols:
                            db.execute("ALTER TABLE shares ADD COLUMN name TEXT")
                        db.execute("CREATE INDEX IF NOT EXISTS idx_share_refs_image ON share_refs(image)")
                        db.execute("CREATE INDEX IF NOT EXISTS idx_instance_art_thumb ON instance_art(thumb) WHERE thumb IS NOT NULL")
                        db.execute("CREATE INDEX IF NOT EXISTS idx_instance_art_kind_created ON instance_art(kind, created DESC, id DESC)")
                        db.execute("CREATE INDEX IF NOT EXISTS idx_shares_draft_created ON shares(created) WHERE document IS NULL")
                    _share_db_ready = True
        with db:
            yield db
    finally:
        db.close()


def prune_shares(db):
    c1 = db.execute("DELETE FROM shares WHERE document IS NULL AND created < ?", (int(time.time()) - 86400,))
    c2 = db.execute(
        "DELETE FROM share_images WHERE NOT EXISTS (SELECT 1 FROM share_refs WHERE share_refs.image=share_images.hash) "
        "AND NOT EXISTS (SELECT 1 FROM instance_art WHERE instance_art.image=share_images.hash OR instance_art.thumb=share_images.hash)"
    )
    if (c1.rowcount or 0) + (c2.rowcount or 0) > 0:
        try:
            db.execute("PRAGMA incremental_vacuum(64)")
        except sqlite3.Error:
            pass


def art_name(name):
    text = unicodedata.normalize("NFKD", str(name).lower().replace("æ", "ae").replace("œ", "oe"))
    return re.sub(r"[^a-z0-9]+", " ", "".join(c for c in text if not unicodedata.combining(c))).strip()


def art_image(mime, body):
    head = body[:4096].lstrip(b"\xef\xbb\xbf \t\r\n")
    return {"image/png": body.startswith(b"\x89PNG\r\n\x1a\n"), "image/jpeg": body.startswith(b"\xff\xd8\xff"),
            "image/gif": body.startswith((b"GIF87a", b"GIF89a")), "image/bmp": body.startswith(b"BM"),
            "image/webp": body.startswith(b"RIFF") and body[8:12] == b"WEBP",
            "image/avif": body[4:8] == b"ftyp" and (b"avif" in body[:64] or b"avis" in body[:64]),
            "image/svg+xml": head.startswith((b"<svg", b"<?xml")) and b"<svg" in head}.get(mime, False)


def account_asset_valid(mime, body):
    if not body or mime not in ACCOUNT_ASSET_MIMES:
        return False
    if mime.startswith("image/"):
        return art_image(mime, body)
    return len(body) <= 15 * 1024 * 1024


_account_db_ready = False
_account_db_init_lock = threading.Lock()
account_lock = threading.Lock()
registrations, registrations_lock = collections.OrderedDict(), threading.Lock()
_DUMMY_PASSWORD_HASH = "pbkdf2_sha256$310000$00000000000000000000000000000000$0000000000000000000000000000000000000000000000000000000000000000"


def too_many_registrations(ip):
    now = time.time()
    with registrations_lock:
        for k in list(registrations):
            kept = [t for t in registrations[k] if now - t < 3600]
            if kept:
                registrations[k] = kept
            else:
                del registrations[k]
        return len(registrations.get(ip, [])) >= 10 or sum(map(len, registrations.values())) >= 100


def record_registration(ip):
    now = time.time()
    with registrations_lock:
        if ip in registrations:
            registrations.move_to_end(ip)
        elif len(registrations) >= MAX_FAILURE_IPS:
            registrations.popitem(last=False)
        registrations.setdefault(ip, []).append(now)


@contextlib.contextmanager
def account_db():
    global _account_db_ready
    os.makedirs(CACHE, exist_ok=True)
    db_path = os.path.join(CACHE, "accounts.sqlite3")
    is_new = not os.path.exists(db_path) or os.path.getsize(db_path) == 0
    db = sqlite3.connect(db_path, timeout=30)
    if is_new:
        try:
            os.chmod(db_path, 0o600)
        except OSError:
            pass
    try:
        db.execute("PRAGMA foreign_keys=ON")
        db.execute("PRAGMA busy_timeout=5000")
        db.execute("PRAGMA temp_store=MEMORY")
        if not _account_db_ready:
            with _account_db_init_lock:
                if not _account_db_ready:
                    try:
                        if is_new:
                            db.execute("PRAGMA auto_vacuum=INCREMENTAL")
                        db.execute("PRAGMA journal_mode=WAL")
                    except sqlite3.Error:
                        pass
                    with db:
                        db.execute(
                            "CREATE TABLE IF NOT EXISTS users ("
                            "id INTEGER PRIMARY KEY AUTOINCREMENT, "
                            "username TEXT NOT NULL UNIQUE COLLATE NOCASE, "
                            "password_hash TEXT NOT NULL, "
                            "created INTEGER NOT NULL)"
                        )
                        db.execute(
                            "CREATE TABLE IF NOT EXISTS account_sessions ("
                            "token_hash TEXT PRIMARY KEY, "
                            "user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, "
                            "remember INTEGER NOT NULL DEFAULT 0, "
                            "created INTEGER NOT NULL, "
                            "expires INTEGER NOT NULL)"
                        )
                        db.execute(
                            "CREATE TABLE IF NOT EXISTS account_state ("
                            "user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, "
                            "revision INTEGER NOT NULL DEFAULT 0, "
                            "updated INTEGER NOT NULL, "
                            "data TEXT NOT NULL)"
                        )
                        db.execute(
                            "CREATE TABLE IF NOT EXISTS account_images ("
                            "hash TEXT PRIMARY KEY, "
                            "mime TEXT NOT NULL, "
                            "data BLOB NOT NULL, "
                            "size INTEGER NOT NULL)"
                        )
                        db.execute(
                            "CREATE TABLE IF NOT EXISTS account_image_refs ("
                            "user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, "
                            "image TEXT NOT NULL REFERENCES account_images(hash), "
                            "created INTEGER NOT NULL DEFAULT 0, "
                            "PRIMARY KEY (user_id, image))"
                        )
                        db.execute("CREATE INDEX IF NOT EXISTS idx_account_sessions_user ON account_sessions(user_id)")
                        db.execute("CREATE INDEX IF NOT EXISTS idx_account_sessions_expires ON account_sessions(expires)")
                        db.execute("CREATE INDEX IF NOT EXISTS idx_account_image_refs_image ON account_image_refs(image)")
                    _account_db_ready = True
        with db:
            yield db
    finally:
        db.close()


def hash_password(password):
    salt = secrets.token_bytes(16)
    dk = hashlib.pbkdf2_hmac("sha256", password.encode("utf-8"), salt, ACCOUNT_PBKDF2_ITERS)
    return f"pbkdf2_sha256${ACCOUNT_PBKDF2_ITERS}${salt.hex()}${dk.hex()}"


def verify_password(password, stored):
    try:
        algo, iters_s, salt_hex, dk_hex = stored.split("$", 3)
        if algo != "pbkdf2_sha256":
            return False
        iters = int(iters_s)
        salt = bytes.fromhex(salt_hex)
        expected = bytes.fromhex(dk_hex)
        if not (10000 <= iters <= 5000000) or len(salt) < 8 or len(expected) != 32:
            return False
        actual = hashlib.pbkdf2_hmac("sha256", password.encode("utf-8"), salt, iters)
        return hmac.compare_digest(actual, expected)
    except Exception:
        return False


def valid_username(username):
    return isinstance(username, str) and bool(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{1,31}", username))


def valid_password(password):
    return isinstance(password, str) and 8 <= len(password) <= 128


def valid_account_state(state):
    if not isinstance(state, dict) or state.get("version") != 1:
        return False
    decks = state.get("decks")
    settings = state.get("settings")
    images = state.get("images")
    if not isinstance(decks, list) or len(decks) > 500:
        return False
    if not isinstance(settings, dict):
        return False
    if not isinstance(images, dict) or len(images) > 10000:
        return False
    if not all(isinstance(k, str) and re.fullmatch(r"[\w-]{1,64}", k) and isinstance(v, str) and re.fullmatch(r"[a-f0-9]{64}", v) for k, v in images.items()):
        return False
    for list_field in ("presets", "calibrationProfiles", "frameSets"):
        val = state.get(list_field)
        if val is not None and (not isinstance(val, list) or len(val) > 500):
            return False
    for d in decks:
        if not isinstance(d, dict) or not isinstance(d.get("id"), str) or not isinstance(d.get("entries"), list) or len(d["entries"]) > 2000:
            return False
    return True


def prune_account_data(db, user_id=None, keep_hashes=None):
    now = int(time.time())
    c1 = db.execute("DELETE FROM account_sessions WHERE expires <= ?", (now,))
    c2_count = 0
    if user_id is not None and keep_hashes is not None:
        cutoff = now - 300
        rows = db.execute("SELECT image FROM account_image_refs WHERE user_id=? AND created < ?", (user_id, cutoff)).fetchall()
        stale = [(user_id, r[0]) for r in rows if r[0] not in keep_hashes]
        if stale:
            c2 = db.executemany("DELETE FROM account_image_refs WHERE user_id=? AND image=?", stale)
            c2_count = c2.rowcount or 0
    c3 = db.execute(
        "DELETE FROM account_images WHERE NOT EXISTS ("
        "SELECT 1 FROM account_image_refs WHERE account_image_refs.image=account_images.hash)"
    )
    if (c1.rowcount or 0) + c2_count + (c3.rowcount or 0) > 0:
        try:
            db.execute("PRAGMA incremental_vacuum(64)")
        except sqlite3.Error:
            pass


def shared_document(token):
    with share_db() as db:
        row = db.execute("SELECT document FROM shares WHERE id=? AND document IS NOT NULL", (token,)).fetchone()
    return row[0] if row else None


def valid_share_document(doc):
    if not isinstance(doc, dict) or doc.get("app") != "proxy-press" or doc.get("type") != "linked-deck" or doc.get("version") != 1:
        return False
    d, images, settings = doc.get("deck"), doc.get("images"), doc.get("settings")
    if not isinstance(d, dict) or not isinstance(images, dict) or not isinstance(settings, dict) or len(images) > 4000:
        return False
    entries = d.get("entries")
    if not isinstance(entries, list) or not 1 <= len(entries) <= 2000:
        return False
    keys, count = set(), 0
    for e in entries:
        if not isinstance(e, dict) or type(e.get("qty")) is not int or not 0 <= e["qty"] <= 999:
            return False
        count += e["qty"]
        if not isinstance(e.get("faces"), list) or not 1 <= len(e["faces"]) <= 8:
            return False
        for f in e["faces"]:
            if not isinstance(f, dict) or not isinstance(f.get("custom"), str):
                return False
            keys.add(f["custom"])
            t = f.get("template")
            if t is not None:
                if not isinstance(t, dict):
                    return False
                keys.update(t[k] for k in ("artKey", "frameKey", "popKey") if isinstance(t.get(k), str))
    for f in (d.get("cardback"), {"custom": settings.get("backImage")}):
        if isinstance(f, dict) and isinstance(f.get("custom"), str):
            keys.add(f["custom"])
    return 0 < count <= 20000 and keys <= images.keys() and all(isinstance(k, str) and re.fullmatch(r"[\w-]{1,64}", k) and isinstance(v, str) and re.fullmatch(r"[a-f0-9]{64}", v) for k, v in images.items())


_secret_lock = threading.Lock()
SECRET = None


def session_secret():
    """Kept in the cache volume so logins survive restarts; changing PASSWORD signs everyone out."""
    path = os.path.join(CACHE, "session.key")
    try:
        with open(path, "rb") as f:
            key = f.read()
        if len(key) != 32:
            raise OSError("invalid key length")
    except OSError:
        key = os.urandom(32)
        tmp = f"{path}.{os.getpid()}.{threading.get_ident()}.tmp"
        try:
            os.makedirs(CACHE, exist_ok=True)
            with os.fdopen(os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "wb") as f:
                f.write(key)
            os.replace(tmp, path)
        except OSError as err:
            try:
                os.unlink(tmp)
            except OSError:
                pass
            sys.stderr.write(f"[proxypress] warning: could not persist {path}: {err}\n")
    return hmac.new(key, PASSWORD.encode(), hashlib.sha256).digest()


def get_secret():
    global SECRET
    if SECRET is not None:
        return SECRET
    with _secret_lock:
        if SECRET is None:
            SECRET = session_secret()
        return SECRET


def cache_get(key, ttl):
    now = time.time()
    with mem_lock:
        hit = mem_cache.get(key)
        if hit is not None:
            t, val, size, is_json = hit
            if now - t < ttl:
                mem_cache.move_to_end(key)
                return json.loads(val) if is_json else val
            mem_size[0] -= mem_cache.pop(key)[2]
    try:
        with open(os.path.join(CACHE, hashlib.sha256(key.encode()).hexdigest() + ".json"), "rb") as f:
            t, body = json.loads(f.read())
        if now - t < ttl:
            cache_mem(key, t, body)
            return body
    except (OSError, ValueError):
        pass
    return None


def cache_mem(key, t, body, serialized=None):
    if isinstance(body, str):
        val, is_json = body, False
        size = len(body.encode("utf-8"))
    else:
        val = serialized if serialized is not None else json.dumps(body)
        is_json = True
        size = len(val.encode("utf-8"))
    if size > 256 * 1024:
        return
    with mem_lock:
        if key in mem_cache:
            mem_size[0] -= mem_cache.pop(key)[2]
        while mem_cache and mem_size[0] + size > MEM_CACHE_BYTES:
            _, (_, _, evicted_size, _) = mem_cache.popitem(last=False)
            mem_size[0] -= evicted_size
        mem_cache[key] = (t, val, size, is_json)
        mem_size[0] += size


def singleflight(key, fn):
    """Coalesce concurrent upstream fetches for the same cache key."""
    with inflight_lock:
        slot = inflight.get(key)
        if slot is None:
            slot = {"ev": threading.Event(), "val": None, "err": None}
            inflight[key] = slot
            leader = True
        else:
            leader = False
    if not leader:
        slot["ev"].wait()
        if slot["err"] is not None:
            raise slot["err"]
        return slot["val"]
    try:
        slot["val"] = fn()
        return slot["val"]
    except BaseException as exc:
        slot["err"] = exc
        raise
    finally:
        with inflight_lock:
            inflight.pop(key, None)
        slot["ev"].set()


def _prune_disk_cache(now):
    try:
        entries = []
        for n in os.listdir(CACHE):
            p = os.path.join(CACHE, n)
            if n.endswith(".tmp"):
                try:
                    if now - os.path.getmtime(p) > 3600:
                        os.remove(p)
                except OSError:
                    pass
                continue
            if not n.endswith(".json"):
                continue
            try:
                entries.append((os.path.getmtime(p), p))
            except OSError:
                continue
        entries.sort()
        for idx, (m, p) in enumerate(entries):
            if now - m > CARD_TTL or len(entries) - idx > DISK_CACHE_FILES:
                try:
                    os.remove(p)
                except OSError:
                    pass
    except OSError:
        pass


def cache_put(key, body):
    t = time.time()
    serialized = None if isinstance(body, str) else json.dumps(body)
    cache_mem(key, t, body, serialized=serialized)
    tmp = None
    try:
        os.makedirs(CACHE, exist_ok=True)
        path = os.path.join(CACHE, hashlib.sha256(key.encode()).hexdigest() + ".json")
        tmp = f"{path}.{threading.get_ident()}.tmp"
        with open(tmp, "w", encoding="utf-8") as f:
            if serialized is not None:
                f.write(f"[{t},{serialized}]")
            else:
                json.dump([t, body], f)
        os.replace(tmp, path)
        tmp = None
        # Hourly: drop expired files, stale temp files, then oldest over the file limit.
        with mem_lock:
            due = t - disk_pruned[0] > 3600
            if due:
                disk_pruned[0] = t
        if due:
            threading.Thread(target=_prune_disk_cache, args=(t,), daemon=True).start()
    except OSError:
        if tmp:
            try:
                os.unlink(tmp)
            except OSError:
                pass


def scryfall(path, body=None):
    """One request to api.scryfall.com, spaced 100 ms apart as Scryfall asks."""
    _wait_sf_slot()
    req = urllib.request.Request("https://api.scryfall.com" + path, data=json.dumps(body).encode() if body is not None else None,
                                 method="POST" if body is not None else "GET",
                                 headers={"Accept": "application/json", "Content-Type": "application/json", "User-Agent": "ProxyPress/1.0"})
    try:
        with _urlopen(req, timeout=60) as r:
            return r.status, json.loads(_read_upstream(r, MAX_UPSTREAM))
    except urllib.error.HTTPError as e:
        with e:
            raw = e.read(64 * 1024) or b"{}"
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {"object": "error", "details": f"Scryfall returned HTTP {e.code}"}


def ident_key(i):
    return "id:" + json.dumps({k: str(v).lower() for k, v in i.items()}, sort_keys=True)


def ident_match(i, c):
    if "id" in i:
        return str(c.get("id", "")).lower() == str(i["id"]).lower()
    if "oracle_id" in i:
        return str(c.get("oracle_id", "")).lower() == str(i["oracle_id"]).lower()
    if "illustration_id" in i:
        return str(c.get("illustration_id", "")).lower() == str(i["illustration_id"]).lower()
    if "mtgo_id" in i:
        return str(c.get("mtgo_id", "")) == str(i["mtgo_id"])
    if "multiverse_id" in i:
        return i["multiverse_id"] in (c.get("multiverse_ids") or [])
    if "collector_number" in i:
        return str(c.get("set", "")).lower() == str(i.get("set", "")).lower() and str(c.get("collector_number", "")).lower() == str(i["collector_number"]).lower()
    names = [c.get("name", "")] + [f.get("name", "") for f in c.get("card_faces") or []]
    return str(i.get("name", "")).lower() in [n.lower() for n in names] and ("set" not in i or str(c.get("set", "")).lower() == str(i["set"]).lower())


def collection(identifiers):
    """/cards/collection, answered card by card from the cache where possible."""
    data, todo = [], []
    for i in identifiers:
        hit = cache_get(ident_key(i), CARD_TTL)
        if hit is not None:
            data.append(hit)
        else:
            todo.append(i)
    not_found = []
    if todo:
        status, j = scryfall("/cards/collection", {"identifiers": todo})
        if status != 200:
            return status, j
        fresh, not_found = j.get("data") or [], j.get("not_found") or []
        for c in fresh:
            if isinstance(c, dict) and c.get("id"):
                cache_put(ident_key({"id": c["id"]}), c)
        for i in todo:
            c = next((c for c in fresh if ident_match(i, c)), None)
            if c is not None:
                cache_put(ident_key(i), c)
        data += fresh
    return 200, {"object": "list", "not_found": not_found, "data": data}


failures, failures_lock = collections.OrderedDict(), threading.Lock()


def too_many_failures(ip):
    now = time.time()
    with failures_lock:
        for k in list(failures):
            kept = [t for t in failures[k] if now - t < 900]
            if kept:
                failures[k] = kept
            else:
                del failures[k]
        return len(failures.get(ip, [])) >= 8 or sum(map(len, failures.values())) >= 200


def record_failure(ip):
    now = time.time()
    with failures_lock:
        if ip in failures:
            failures.move_to_end(ip)
        elif len(failures) >= MAX_FAILURE_IPS:
            failures.popitem(last=False)
        failures.setdefault(ip, []).append(now)


def _tier_burst(rpm, cap, div=3):
    return max(1, min(cap, max(rpm // div, min(rpm, 10))))


class RateLimiter:
    """In-memory multi-tier token-bucket rate limiter with global circuit breaker and auto-ban."""

    def __init__(self):
        self._lock = threading.Lock()
        self._tiers = {
            "general": (float(RATE_LIMIT_RPM), float(_tier_burst(RATE_LIMIT_RPM, 200, 3))),
            "api": (float(RATE_LIMIT_API_RPM), float(_tier_burst(RATE_LIMIT_API_RPM, 60, 3))),
            "auth": (float(RATE_LIMIT_AUTH_RPM), float(max(1, min(25, RATE_LIMIT_AUTH_RPM)))),
        }
        self._global_rpm = float(RATE_LIMIT_GLOBAL_RPM)
        self._global_burst = float(_tier_burst(RATE_LIMIT_GLOBAL_RPM, 600, 5))
        self._global = [self._global_burst, time.monotonic()]
        self._buckets = collections.OrderedDict()
        self._strikes = collections.OrderedDict()
        self._bans = collections.OrderedDict()

    def is_banned(self, ip):
        if not RATE_LIMIT_ENABLED or DDOS_BAN_SECONDS <= 0:
            return False
        now = time.monotonic()
        with self._lock:
            until = self._bans.get(ip)
            if until is None:
                return False
            if until > now:
                return True
            del self._bans[ip]
            return False

    def _refill_and_take(self, key, rpm, burst, now):
        rate = rpm / 60.0
        entry = self._buckets.get(key)
        if entry is None:
            tokens = burst
        else:
            tokens = min(burst, entry[0] + max(0.0, now - entry[1]) * rate)
            self._buckets.move_to_end(key)
        if tokens < 1.0:
            self._buckets[key] = [tokens, now]
            if len(self._buckets) > MAX_RATE_IPS * 3:
                self._buckets.popitem(last=False)
            return False, max(1, int((1.0 - tokens) / rate) + 1)
        self._buckets[key] = [tokens - 1.0, now]
        if len(self._buckets) > MAX_RATE_IPS * 3:
            self._buckets.popitem(last=False)
        return True, 0

    def _record_strike(self, ip, now):
        if DDOS_BAN_SECONDS <= 0:
            return False
        hist = [t for t in self._strikes.get(ip, []) if now - t < 60.0]
        hist.append(now)
        self._strikes[ip] = hist
        self._strikes.move_to_end(ip)
        if len(self._strikes) > MAX_RATE_IPS:
            self._strikes.popitem(last=False)
        if len(hist) >= DDOS_BAN_STRIKES:
            self._bans[ip] = now + DDOS_BAN_SECONDS
            self._bans.move_to_end(ip)
            if len(self._bans) > MAX_RATE_IPS:
                self._bans.popitem(last=False)
            del self._strikes[ip]
            return True
        return False

    def check(self, ip, tier="general"):
        if not RATE_LIMIT_ENABLED:
            return True, 0, False
        now = time.monotonic()
        with self._lock:
            until = self._bans.get(ip)
            if until is not None:
                if until > now:
                    return False, max(1, int(until - now) + 1), True
                del self._bans[ip]

            # Global circuit breaker across all IPs
            g_rate = self._global_rpm / 60.0
            g_tokens = min(self._global_burst, self._global[0] + max(0.0, now - self._global[1]) * g_rate)
            if g_tokens < 1.0:
                self._global[0], self._global[1] = g_tokens, now
                return False, max(1, int((1.0 - g_tokens) / g_rate) + 1), False

            rpm, burst = self._tiers.get(tier, self._tiers["general"])
            ok, retry = self._refill_and_take((ip, tier), rpm, burst, now)
            if not ok:
                banned = self._record_strike(ip, now)
                return False, (DDOS_BAN_SECONDS if banned else retry), banned

            if tier != "general":
                g_ip_rpm, g_ip_burst = self._tiers["general"]
                ok_gen, retry_gen = self._refill_and_take((ip, "general"), g_ip_rpm, g_ip_burst, now)
                if not ok_gen:
                    banned = self._record_strike(ip, now)
                    return False, (DDOS_BAN_SECONDS if banned else retry_gen), banned

            self._global[0], self._global[1] = g_tokens - 1.0, now
            return True, 0, False


rate_limiter = RateLimiter()


def make_session(days=SESSION_DAYS, hours=None):
    ttl = int(hours * 3600) if hours is not None else int(days * 86400)
    exp = str(int(time.time()) + ttl)
    return exp + "." + hmac.new(get_secret(), exp.encode(), hashlib.sha256).hexdigest()


def valid_session(value):
    exp, _, sig = (value or "").partition(".")
    if not exp.isdigit() or int(exp) < time.time():
        return False
    return hmac.compare_digest(sig, hmac.new(get_secret(), exp.encode(), hashlib.sha256).hexdigest())


def page_csp(page_bytes):
    hashes = " ".join("'sha256-%s'" % base64.b64encode(hashlib.sha256(m.encode()).digest()).decode()
                      for m in re.findall(r"<script>(.*?)</script>", page_bytes.decode(), re.S))
    return "; ".join([
        "default-src 'self'",
        f"script-src 'self' {hashes}",
        "style-src 'self' 'unsafe-inline'",
        "font-src 'self'",
        "img-src 'self' data: blob: https://cards.scryfall.io https://svgs.scryfall.io https://img.mpcautofill.com https://cdn.mpcautofill.com",
        "connect-src 'self' data: blob: https://api.scryfall.com https://cards.scryfall.io https://img.mpcautofill.com https://cdn.mpcautofill.com" + (" " + PUBLIC_URL if PUBLIC_URL else ""),
        "object-src 'none'",
        "base-uri 'none'",
        "form-action 'self'",
        "frame-ancestors 'none'",
    ])


page_cache, page_lock = {}, threading.Lock()
og_cache, og_lock = [0, None, None], threading.Lock()


def valid_host(host):
    return host if re.fullmatch(r"[A-Za-z0-9.-]+(:\d{1,5})?", host or "") else ""


def page_response(host, https, preview_tags_fn):
    safe_host = valid_host(host)
    mtime = os.path.getmtime(PAGE) if os.path.isfile(PAGE) else 0
    key = (mtime, safe_host, https, PUBLIC_URL)
    with page_lock:
        hit = page_cache.get(key)
    if hit:
        return hit
    with open(PAGE, "rb") as f:
        body = f.read()
    csp = page_csp(body)
    body = body.replace(b"</title>", b"</title>\n" + preview_tags_fn(safe_host).encode(), 1)
    body = body.replace(b"</head>", ('<meta name="public-url" content="' + html.escape(PUBLIC_URL, quote=True) + '"></head>').encode(), 1)
    etag = f'"{hashlib.sha256(body).hexdigest()[:16]}"'
    res = (body, csp, etag)
    with page_lock:
        if len(page_cache) >= 8:
            page_cache.pop(next(iter(page_cache)))
        page_cache[key] = res
    return res


def og_image_data():
    try:
        st = os.stat(OG_IMAGE)
    except OSError:
        return None, None
    sig = (st.st_mtime_ns, st.st_size)
    with og_lock:
        if og_cache[1] is not None and og_cache[0] == sig:
            return og_cache[1], og_cache[2]
    try:
        with open(OG_IMAGE, "rb") as f:
            body = f.read()
    except OSError:
        return None, None
    etag = f'"{int(st.st_mtime):x}-{st.st_size:x}"'
    with og_lock:
        og_cache[:] = [sig, body, etag]
    return body, etag


LOGIN_PAGE = """<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>Proxy Press · Sign in</title>
<meta name="theme-color" content="#18232e"><!--head--><style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#121a24;color:#edf5fa;font:15px/1.4 system-ui,sans-serif}
form{background:#18232e;border:1px solid #364b5e;border-radius:12px;padding:26px;width:min(340px,calc(100vw - 32px));box-sizing:border-box}
h1{font-size:19px;margin:0 0 4px}h1 span{color:#ad9ff2}p{color:#afc0cf;font-size:13px;margin:0 0 16px}
label{display:block;margin-bottom:6px;font-size:13px}input:focus-visible,button:focus-visible{outline:2px solid #d0c5ff;outline-offset:3px}input{width:100%%;box-sizing:border-box;background:#111a24;border:1px solid #364b5e;border-radius:7px;padding:9px 10px;color:inherit;font:inherit}
button{margin-top:12px;width:100%%;background:#543eaa;color:#f7f3ff;border:1px solid #8a75db;border-radius:7px;padding:9px;font:inherit;font-weight:600;cursor:pointer}
button:hover{background:#624ac2}
.rem{display:flex;align-items:center;gap:8px;margin:10px 0 0;font-size:13px;color:#afc0cf;cursor:pointer}
.rem input{width:auto;margin:0}
.err{color:#ffaaaa;font-size:13px;margin:10px 0 0}</style></head><body>
<form method="post" action="/login"><h1>Proxy<span>Press</span></h1><p>Enter the password to continue.</p>
<input type="text" name="username" value="user" autocomplete="username" style="display:none" aria-hidden="true" tabindex="-1">
<input type="hidden" name="remember_present" value="1">
<label for="password">Password</label>
<input id="password" type="password" name="password" autocomplete="current-password" aria-label="Password" autofocus required>
<label class="rem"><input type="checkbox" name="remember" value="1" checked> Remember me</label>
<button type="submit">Sign in</button>%s</form></body></html>"""
LOGIN_CSP = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"


class Server(http.server.ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True
    request_queue_size = 128

    def __init__(self, *a, **k):
        super().__init__(*a, **k)
        self.slots = threading.BoundedSemaphore(MAX_CONNECTIONS)
        self.ip_conns = {}
        self.ip_conns_lock = threading.Lock()

    def _release_ip_conn(self, peer):
        if not peer:
            return
        with self.ip_conns_lock:
            cur = self.ip_conns.get(peer, 0)
            if cur <= 1:
                self.ip_conns.pop(peer, None)
            else:
                self.ip_conns[peer] = cur - 1

    def process_request(self, request, client_address):
        peer = client_address[0] if client_address else ""
        track_ip = bool(RATE_LIMIT_ENABLED and peer and not _is_trusted_proxy_ip(peer))
        if track_ip and peer not in ("127.0.0.1", "::1") and rate_limiter.is_banned(peer):
            self.shutdown_request(request)
            return
        if track_ip:
            with self.ip_conns_lock:
                cur = self.ip_conns.get(peer, 0)
                if cur >= MAX_CONNS_PER_IP:
                    self.shutdown_request(request)
                    return
                self.ip_conns[peer] = cur + 1
        if not self.slots.acquire(blocking=False):
            if track_ip:
                self._release_ip_conn(peer)
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, client_address)
        except Exception:
            self.slots.release()
            if track_ip:
                self._release_ip_conn(peer)
            self.shutdown_request(request)
            raise

    def process_request_thread(self, request, client_address):
        peer = client_address[0] if client_address else ""
        track_ip = bool(RATE_LIMIT_ENABLED and peer and not _is_trusted_proxy_ip(peer))
        try:
            super().process_request_thread(request, client_address)
        finally:
            self.slots.release()
            if track_ip:
                self._release_ip_conn(peer)


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    timeout = SOCKET_TIMEOUT
    server_version = "ProxyPress"
    sys_version = ""

    def setup(self):
        super().setup()
        self._req_count = 0

    def handle_one_request(self):
        self._req_count = getattr(self, "_req_count", 0) + 1
        if self._req_count >= MAX_REQUESTS_PER_CONN:
            self.close_connection = True
        try:
            super().handle_one_request()
        except (TimeoutError, socket.timeout, ConnectionResetError, BrokenPipeError):
            self.close_connection = True

    def parse_request(self):
        if not super().parse_request():
            return False
        if len(self.path) > MAX_URI_LEN:
            self.close_connection = True
            self.send_error(414, "Request-URI Too Long")
            return False
        if len(self.headers) > MAX_HEADERS:
            self.close_connection = True
            self.send_error(431, "Request Header Fields Too Large")
            return False
        return True

    def _rate_tier(self, route, method):
        if route in ("/login", "/logout", "/account/login", "/account/register", "/account/logout", "/account/password"):
            return "auth"
        if (
            route.startswith(("/sf/", "/mpc/", "/suggest/"))
            or route == "/deck"
            or route == "/account/state"
            or (method == "POST" and (
                route in ("/shares", "/art")
                or (route.startswith("/shares/") and not route.endswith("/images"))
                or (route.startswith("/art/") and route.endswith("/delete"))
            ))
        ):
            return "api"
        return "general"

    def _enforce_rate_limit(self, route, method):
        client_addr = getattr(self, "client_address", None)
        if not RATE_LIMIT_ENABLED or not client_addr:
            return True
        if route == "/healthz" and client_addr[0] in ("127.0.0.1", "::1"):
            return True
        ip = self.client_ip()
        tier = self._rate_tier(route, method)
        allowed, retry_after, banned = rate_limiter.check(ip, tier)
        if allowed:
            return True
        self.close_connection = True
        extra = [("Retry-After", str(retry_after))]
        msg = "Temporarily blocked due to excessive requests. Try again later." if banned else "Too many requests. Please slow down and try again."
        if route.startswith(("/mpc/", "/assets/", "/deck", "/sym/", "/sf/", "/shares", "/art", "/account", "/suggest/")):
            self.send(429, json.dumps({"name": "Rate limited", "message": msg}).encode(), "application/json", extra)
        else:
            self.send(429, msg.encode(), "text/plain", extra)
        return False

    def behind_proxy(self):
        return _is_trusted_proxy_ip(self.client_address[0])

    def client_ip(self):
        peer = self.client_address[0]
        if not self.behind_proxy():
            return peer
        if TRUST_CF_PROXY:
            cf = self.headers.get("CF-Connecting-IP", "").strip()
            if cf:
                try:
                    ipaddress.ip_address(cf)
                    return cf
                except ValueError:
                    pass
        xff = self.headers.get("X-Forwarded-For", "")
        if xff:
            hops = [part.strip() for part in xff.split(",") if part.strip()]
            valid_hops = []
            for hop in hops:
                try:
                    ipaddress.ip_address(hop)
                    valid_hops.append(hop)
                except ValueError:
                    continue
            for hop in reversed(valid_hops):
                if not _is_trusted_proxy_ip(hop):
                    return hop
            if valid_hops:
                return valid_hops[0]
        return peer

    def https(self):
        return self.behind_proxy() and self.headers.get("X-Forwarded-Proto") == "https"

    def _same_origin(self):
        sec_site = self.headers.get("Sec-Fetch-Site")
        if sec_site == "cross-site":
            return False
        origin = self.headers.get("Origin")
        if not origin:
            return True
        if origin == "null":
            return sec_site == "same-origin"
        return urllib.parse.urlsplit(origin).netloc == self.headers.get("Host")

    def _read_exact_deadline(self, length, timeout_s):
        deadline = time.monotonic() + timeout_s
        chunks = []
        remaining = length
        try:
            while remaining > 0:
                if time.monotonic() > deadline:
                    self.close_connection = True
                    return None, "timeout"
                chunk = self.rfile.read(min(remaining, 65536))
                if not chunk:
                    break
                chunks.append(chunk)
                remaining -= len(chunk)
        except (TimeoutError, socket.timeout):
            self.close_connection = True
            return None, "timeout"
        body = b"".join(chunks)
        self._body_consumed = True
        if len(body) != length:
            self.close_connection = True
            return None, "incomplete"
        return body, None

    def _read_body(self, limit, too_large_msg="Request body too large."):
        raw_len = self.headers.get("Content-Length")
        if raw_len is None or raw_len == "":
            self.close_connection = True
            return None, (411, {"message": "Content-Length header is required."})
        try:
            length = int(raw_len)
        except ValueError:
            self.close_connection = True
            return None, (400, {"message": "Invalid Content-Length header."})
        if length < 0:
            self.close_connection = True
            return None, (400, {"message": "Invalid Content-Length header."})
        if length > limit:
            self.close_connection = True
            return None, (413, {"message": too_large_msg})
        timeout_s = BODY_READ_TIMEOUT * 2 if limit > MAX_BODY * 4 else BODY_READ_TIMEOUT
        body, err = self._read_exact_deadline(length, timeout_s)
        if err == "timeout":
            return None, (408, {"message": "Request body timed out. Try again."})
        if err == "incomplete":
            return None, (400, {"message": "The upload was interrupted. Try again."})
        return body, None

    def send_304(self, extra=()):
        self.send_response(304)
        for k, v in extra:
            if k in ("ETag", "Cache-Control", "Vary"):
                self.send_header(k, v)
        if self.close_connection:
            self.send_header("Connection", "close")
        self.end_headers()

    def send(self, status, body, ctype, extra=()):
        cmd = getattr(self, "command", "GET")
        headers = getattr(self, "headers", None)
        if cmd == "POST" and not getattr(self, "_body_consumed", False) and headers is not None:
            if headers.get("Content-Length") not in (None, "", "0") or headers.get("Transfer-Encoding"):
                self.close_connection = True
        etag = next((v for k, v in extra if k == "ETag"), None)
        inm = headers.get("If-None-Match") if headers is not None else None
        if status == 200 and _etag_matches(inm, etag):
            self.send_304(extra)
            return
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        if not any(k == "Cache-Control" for k, _ in extra):
            self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Referrer-Policy", "same-origin")
        self.send_header("X-Frame-Options", "DENY")
        if self.https():
            self.send_header("Cross-Origin-Opener-Policy", "same-origin")
        if not any(k == "Cross-Origin-Resource-Policy" for k, _ in extra):
            self.send_header("Cross-Origin-Resource-Policy", "same-origin")
        self.send_header("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
        if self.close_connection:
            self.send_header("Connection", "close")
        for k, v in extra:
            self.send_header(k, v)
        self.end_headers()
        if cmd != "HEAD":
            self.wfile.write(body)

    def preview_tags(self, host=None):
        safe_host = valid_host(self.headers.get("Host", "") if host is None else host)
        base = ("https" if self.https() else "http") + "://" + safe_host if safe_host else ""
        tags = [("og:type", "website"), ("og:site_name", "Proxy Press"), ("og:title", "Proxy Press"), ("og:description", OG_DESCRIPTION),
                ("og:image", base + "/og.png"), ("og:image:width", "1200"), ("og:image:height", "630"), ("og:url", base + "/")]
        return ("\n".join(f'<meta property="{k}" content="{v}">' for k, v in tags)
                + f'\n<meta name="description" content="{OG_DESCRIPTION}">\n<meta name="twitter:card" content="summary_large_image">')

    def login_page(self, status, error=""):
        icon = ""
        try:
            with open(PAGE, encoding="utf-8") as f:
                m = re.search(r'<link rel="icon"[^>]*>', f.read(8192))
                icon = m.group(0) if m else ""
        except OSError:
            pass
        page = (LOGIN_PAGE % error).replace("<!--head-->", self.preview_tags() + icon)
        self.send(status, page.encode(), "text/html; charset=utf-8", [("Content-Security-Policy", LOGIN_CSP)])

    def signed_in(self):
        if PASSWORD:
            for part in self.headers.get("Cookie", "").split(";"):
                name, _, value = part.strip().partition("=")
                if name == COOKIE and valid_session(value):
                    return True
            return False
        if AUTH:
            ip = self.client_ip()
            if too_many_failures(ip):
                self._rate_limited = True
                return False
            self._rate_limited = False
            expected = "Basic " + base64.b64encode(AUTH.encode()).decode()
            auth_hdr = self.headers.get("Authorization", "")
            if hmac.compare_digest(auth_hdr.encode(), expected.encode()):
                return True
            if auth_hdr:
                record_failure(ip)
            return False
        return True

    def refuse(self):
        if AUTH and not PASSWORD and getattr(self, "_rate_limited", False):
            return self.send(429, b"Too many failed login attempts. Try again in 15 minutes.", "text/plain")
        if self.path.startswith(("/mpc/", "/assets/", "/deck", "/sym/", "/sf/", "/shares", "/art", "/account")):
            return self.send(401, b'{"name":"Signed out","message":"Sign in again"}', "application/json")
        if PASSWORD:
            return self.login_page(200)
        self.send(401, b"Login required", "text/plain", [("WWW-Authenticate", 'Basic realm="Proxy Press", charset="UTF-8"')])

    def share_json(self, status, data, extra=()):
        return self.send(status, json.dumps(data, ensure_ascii=True).encode(), "application/json", extra)

    def _cookie_value(self, target):
        for part in self.headers.get("Cookie", "").split(";"):
            name, _, value = part.strip().partition("=")
            if name == target:
                return value
        return ""

    def _account_cookie_header(self, token, remember):
        secure = "; Secure" if self.https() else ""
        if not token:
            return ("Set-Cookie", f"{ACCOUNT_COOKIE}=; Max-Age=0; Path=/; HttpOnly; SameSite=Lax{secure}")
        max_age = f"; Max-Age={ACCOUNT_REMEMBER_DAYS * 86400}" if remember else ""
        return ("Set-Cookie", f"{ACCOUNT_COOKIE}={token}{max_age}; Path=/; HttpOnly; SameSite=Lax{secure}")

    def _current_account(self, db):
        raw_token = self._cookie_value(ACCOUNT_COOKIE)
        if not raw_token:
            return None, False
        token_hash = hashlib.sha256(raw_token.encode("utf-8", "replace")).hexdigest()
        now = int(time.time())
        row = db.execute(
            "SELECT u.id, u.username, u.created, s.remember, s.expires, s.token_hash "
            "FROM account_sessions s JOIN users u ON u.id = s.user_id "
            "WHERE s.token_hash=? AND s.expires > ?",
            (token_hash, now),
        ).fetchone()
        if not row:
            return None, True
        return {
            "id": row[0],
            "username": row[1],
            "created": row[2],
            "remember": bool(row[3]),
            "expires": row[4],
            "token_hash": row[5],
        }, False

    def _account_me_payload(self, db, acct):
        st_row = db.execute(
            "SELECT revision, updated, json_array_length(data, '$.decks') FROM account_state WHERE user_id=?",
            (acct["id"],),
        ).fetchone()
        return {
            "accountsEnabled": True,
            "authenticated": True,
            "user": {"id": acct["id"], "username": acct["username"], "created": acct["created"]},
            "remember": acct["remember"],
            "expires": acct["expires"],
            "hasData": st_row is not None,
            "revision": st_row[0] if st_row else 0,
            "updated": st_row[1] if st_row else None,
            "deckCount": int(st_row[2] or 0) if st_row else 0,
        }

    def _create_account_session(self, db, user_id, remember):
        now = int(time.time())
        ttl = ACCOUNT_REMEMBER_DAYS * 86400 if remember else ACCOUNT_SESSION_HOURS * 3600
        expires = now + ttl
        raw_token = secrets.token_urlsafe(32)
        token_hash = hashlib.sha256(raw_token.encode("utf-8")).hexdigest()
        # Revoke any previously held account session cookie on this client when switching/re-authenticating.
        prev_token = self._cookie_value(ACCOUNT_COOKIE)
        if prev_token:
            prev_hash = hashlib.sha256(prev_token.encode("utf-8", "replace")).hexdigest()
            db.execute("DELETE FROM account_sessions WHERE token_hash=?", (prev_hash,))
        db.execute(
            "INSERT INTO account_sessions (token_hash, user_id, remember, created, expires) VALUES (?,?,?,?,?)",
            (token_hash, user_id, 1 if remember else 0, now, expires),
        )
        # Bound active sessions per user to prevent unbounded table growth.
        db.execute(
            "DELETE FROM account_sessions WHERE user_id=? AND token_hash NOT IN ("
            "SELECT token_hash FROM account_sessions WHERE user_id=? ORDER BY created DESC LIMIT ?)",
            (user_id, user_id, ACCOUNT_MAX_SESSIONS_PER_USER),
        )
        return raw_token, expires

    def account_api(self, route):
        try:
            img_match = re.fullmatch(r"/account/images/([a-f0-9]{64})", route)
            if self.command in ("GET", "HEAD"):
                if route == "/account/me":
                    with account_db() as db:
                        acct, stale = self._current_account(db)
                        if not acct:
                            extra = [self._account_cookie_header("", False)] if stale else []
                            return self.share_json(200, {"accountsEnabled": True, "authenticated": False}, extra)
                        return self.share_json(200, self._account_me_payload(db, acct))
                if route == "/account/state":
                    with account_db() as db:
                        acct, stale = self._current_account(db)
                        if not acct:
                            extra = [self._account_cookie_header("", False)] if stale else []
                            return self.share_json(401, {"message": "Sign in to access your saved decks and settings."}, extra)
                        row = db.execute("SELECT revision, updated, data FROM account_state WHERE user_id=?", (acct["id"],)).fetchone()
                        if not row:
                            return self.share_json(200, {"revision": 0, "updated": None, "state": None})
                        try:
                            state = json.loads(row[2])
                        except ValueError:
                            state = None
                        return self.share_json(200, {"revision": row[0], "updated": row[1], "state": state})
                if img_match:
                    digest = img_match.group(1)
                    with account_db() as db:
                        acct, stale = self._current_account(db)
                        if not acct:
                            extra = [self._account_cookie_header("", False)] if stale else []
                            return self.share_json(401, {"message": "Sign in to access account artwork."}, extra)
                        row = db.execute(
                            "SELECT i.mime, i.data FROM account_images i "
                            "JOIN account_image_refs r ON r.image = i.hash "
                            "WHERE r.user_id=? AND i.hash=?",
                            (acct["id"], digest),
                        ).fetchone()
                    if not row:
                        return self.share_json(404, {"message": "Asset not found."})
                    etag = f'"{digest}"'
                    return self.send(200, row[1], row[0], [
                        ("ETag", etag),
                        ("Cache-Control", "private, max-age=31536000, immutable"),
                        ("Content-Security-Policy", "default-src 'none'; sandbox"),
                    ])
                return self.share_json(404, {"message": "Account endpoint not found."})

            if not self._same_origin():
                return self.share_json(403, {"message": "Open Proxy Press on this server to use accounts."})

            if route == "/account/register":
                ip = self.client_ip()
                if too_many_failures(ip) or too_many_registrations(ip):
                    return self.share_json(429, {"message": "Too many attempts. Try again later."})
                body, err = self._read_body(16 * 1024, "Request body too large.")
                if err:
                    return self.share_json(*err)
                try:
                    payload = json.loads(body)
                except (ValueError, UnicodeError):
                    payload = None
                if not isinstance(payload, dict):
                    return self.share_json(400, {"message": "Invalid registration request."})
                username = (payload.get("username") or "").strip()
                password = payload.get("password")
                remember = bool(payload.get("remember"))
                if not valid_username(username):
                    return self.share_json(400, {"message": "Username must be 2–32 characters using letters, numbers, dots, hyphens, or underscores."})
                if not valid_password(password):
                    return self.share_json(400, {"message": "Password must be 8–128 characters long."})
                pw_hash = hash_password(password)
                now = int(time.time())
                with account_lock, account_db() as db:
                    prune_account_data(db)
                    if db.execute("SELECT 1 FROM users WHERE username=?", (username,)).fetchone():
                        return self.share_json(409, {"message": "That username is already taken."})
                    if db.execute("SELECT COUNT(*) FROM users").fetchone()[0] >= ACCOUNT_MAX_USERS:
                        return self.share_json(409, {"message": "Account registration limit reached on this server."})
                    cur = db.execute("INSERT INTO users (username, password_hash, created) VALUES (?,?,?)", (username, pw_hash, now))
                    user_id = cur.lastrowid
                    raw_token, expires = self._create_account_session(db, user_id, remember)
                    acct = {"id": user_id, "username": username, "created": now, "remember": remember, "expires": expires}
                    resp_body = self._account_me_payload(db, acct)
                record_registration(ip)
                return self.share_json(201, resp_body, [self._account_cookie_header(raw_token, remember)])

            if route == "/account/login":
                ip = self.client_ip()
                if too_many_failures(ip):
                    return self.share_json(429, {"message": "Too many failed sign-in attempts. Try again in 15 minutes."})
                body, err = self._read_body(16 * 1024, "Request body too large.")
                if err:
                    return self.share_json(*err)
                try:
                    payload = json.loads(body)
                except (ValueError, UnicodeError):
                    payload = None
                if not isinstance(payload, dict):
                    return self.share_json(400, {"message": "Invalid sign-in request."})
                username = (payload.get("username") or "").strip() if isinstance(payload.get("username"), str) else ""
                password = payload.get("password")
                remember = bool(payload.get("remember"))
                if not isinstance(password, str) or len(password) > 128:
                    record_failure(ip)
                    return self.share_json(401, {"message": "Wrong username or password."})
                with account_db() as db:
                    row = db.execute("SELECT id, username, password_hash, created FROM users WHERE username=?", (username,)).fetchone()
                stored_hash = row[2] if row else _DUMMY_PASSWORD_HASH
                ok = verify_password(password, stored_hash) and row is not None
                if not ok:
                    record_failure(ip)
                    return self.share_json(401, {"message": "Wrong username or password."})
                user_id, canonical_name, created = row[0], row[1], row[3]
                with account_lock, account_db() as db:
                    prune_account_data(db)
                    raw_token, expires = self._create_account_session(db, user_id, remember)
                    acct = {"id": user_id, "username": canonical_name, "created": created, "remember": remember, "expires": expires}
                    resp_body = self._account_me_payload(db, acct)
                return self.share_json(200, resp_body, [self._account_cookie_header(raw_token, remember)])

            if route == "/account/logout":
                body, err = self._read_body(4096, "Request body too large.")
                if err:
                    return self.share_json(*err)
                try:
                    payload = json.loads(body) if body else {}
                except (ValueError, UnicodeError):
                    payload = {}
                revoke_all = bool(isinstance(payload, dict) and payload.get("all"))
                with account_lock, account_db() as db:
                    acct, _ = self._current_account(db)
                    if acct:
                        if revoke_all:
                            db.execute("DELETE FROM account_sessions WHERE user_id=?", (acct["id"],))
                        else:
                            db.execute("DELETE FROM account_sessions WHERE token_hash=?", (acct["token_hash"],))
                    prune_account_data(db)
                return self.share_json(200, {"authenticated": False}, [self._account_cookie_header("", False)])

            if route == "/account/password":
                ip = self.client_ip()
                if too_many_failures(ip):
                    return self.share_json(429, {"message": "Too many failed attempts. Try again in 15 minutes."})
                body, err = self._read_body(16 * 1024, "Request body too large.")
                if err:
                    return self.share_json(*err)
                try:
                    payload = json.loads(body)
                except (ValueError, UnicodeError):
                    payload = None
                if not isinstance(payload, dict):
                    return self.share_json(400, {"message": "Invalid password change request."})
                current_pw = payload.get("currentPassword")
                new_pw = payload.get("newPassword")
                if not valid_password(new_pw):
                    return self.share_json(400, {"message": "New password must be 8–128 characters long."})
                with account_db() as db:
                    acct, stale = self._current_account(db)
                    if not acct:
                        extra = [self._account_cookie_header("", False)] if stale else []
                        return self.share_json(401, {"message": "Sign in to change your password."}, extra)
                    stored = db.execute("SELECT password_hash FROM users WHERE id=?", (acct["id"],)).fetchone()[0]
                if not isinstance(current_pw, str) or len(current_pw) > 128 or not verify_password(current_pw, stored):
                    record_failure(ip)
                    return self.share_json(401, {"message": "Current password is incorrect."})
                new_hash = hash_password(new_pw)
                with account_lock, account_db() as db:
                    db.execute("UPDATE users SET password_hash=? WHERE id=?", (new_hash, acct["id"]))
                    db.execute("DELETE FROM account_sessions WHERE user_id=? AND token_hash<>?", (acct["id"], acct["token_hash"]))
                return self.share_json(200, {"updated": True})

            if route == "/account/images":
                mime = self.headers.get("Content-Type", "").split(";")[0].lower()
                if mime not in ACCOUNT_ASSET_MIMES:
                    return self.share_json(400, {"message": "Unsupported image or font format."})
                with account_db() as db:
                    acct, stale = self._current_account(db)
                    if not acct:
                        extra = [self._account_cookie_header("", False)] if stale else []
                        return self.share_json(401, {"message": "Sign in to sync artwork."}, extra)
                body, err = self._read_body(MAX_UPSTREAM, "Artwork must be 20 MB or smaller.")
                if err:
                    return self.share_json(*err)
                if not account_asset_valid(mime, body):
                    return self.share_json(400, {"message": "Invalid image or font data."})
                digest = hashlib.sha256(body).hexdigest()
                length = len(body)
                now = int(time.time())
                with account_lock, account_db() as db:
                    linked = db.execute("SELECT 1 FROM account_image_refs WHERE user_id=? AND image=?", (acct["id"], digest)).fetchone()
                    if not linked:
                        used = db.execute(
                            "SELECT COALESCE(SUM(i.size),0) FROM account_images i "
                            "JOIN account_image_refs r ON r.image = i.hash WHERE r.user_id=?",
                            (acct["id"],),
                        ).fetchone()[0]
                        if used + length > ACCOUNT_STORAGE_BYTES:
                            return self.share_json(507, {"message": "Account storage limit reached. Remove unused decks or artwork."})
                    if not db.execute("SELECT 1 FROM account_images WHERE hash=?", (digest,)).fetchone():
                        db.execute("INSERT INTO account_images (hash, mime, data, size) VALUES (?,?,?,?)", (digest, mime, body, length))
                    db.execute("INSERT OR REPLACE INTO account_image_refs (user_id, image, created) VALUES (?,?,?)", (acct["id"], digest, now))
                return self.share_json(200, {"hash": digest})

            if route == "/account/images/check":
                body, err = self._read_body(2 * 1024 * 1024, "Request body too large.")
                if err:
                    return self.share_json(*err)
                try:
                    payload = json.loads(body)
                except (ValueError, UnicodeError):
                    payload = None
                hashes = payload.get("hashes") if isinstance(payload, dict) else None
                if not isinstance(hashes, list) or len(hashes) > 10000 or not all(isinstance(h, str) and re.fullmatch(r"[a-f0-9]{64}", h) for h in hashes):
                    return self.share_json(400, {"message": "Invalid image hash list."})
                now = int(time.time())
                present, missing = [], []
                with account_lock, account_db() as db:
                    acct, stale = self._current_account(db)
                    if not acct:
                        extra = [self._account_cookie_header("", False)] if stale else []
                        return self.share_json(401, {"message": "Sign in to sync artwork."}, extra)
                    # Only report hashes already owned by this user (prevents cross-user existence oracle / unverified linking).
                    owned = {r[0] for r in db.execute("SELECT image FROM account_image_refs WHERE user_id=?", (acct["id"],))}
                    for digest in dict.fromkeys(hashes):
                        if digest in owned:
                            db.execute("UPDATE account_image_refs SET created=? WHERE user_id=? AND image=?", (now, acct["id"], digest))
                            present.append(digest)
                        else:
                            missing.append(digest)
                return self.share_json(200, {"present": present, "missing": missing})

            if route == "/account/state":
                body, err = self._read_body(ACCOUNT_MAX_STATE_BYTES, "Account data exceeds the 16 MB metadata limit.")
                if err:
                    return self.share_json(*err)
                try:
                    payload = json.loads(body)
                except (ValueError, UnicodeError):
                    payload = None
                if not isinstance(payload, dict) or not valid_account_state(payload.get("state")):
                    return self.share_json(400, {"message": "Invalid account data payload."})
                state = payload["state"]
                base_rev = payload.get("baseRevision")
                force = bool(payload.get("force"))
                if base_rev is not None and (type(base_rev) is not int or base_rev < 0):
                    return self.share_json(400, {"message": "Invalid revision number."})
                now = int(time.time())
                needed = set(state["images"].values())
                with account_lock, account_db() as db:
                    acct, stale = self._current_account(db)
                    if not acct:
                        extra = [self._account_cookie_header("", False)] if stale else []
                        return self.share_json(401, {"message": "Sign in to save your decks and settings."}, extra)
                    cur_row = db.execute("SELECT revision, updated FROM account_state WHERE user_id=?", (acct["id"],)).fetchone()
                    cur_rev = cur_row[0] if cur_row else 0
                    cur_updated = cur_row[1] if cur_row else None
                    if base_rev is not None and not force and base_rev != cur_rev:
                        return self.share_json(409, {
                            "message": "Your account was updated on another device.",
                            "revision": cur_rev,
                            "updated": cur_updated,
                        })
                    if needed:
                        refs = {r[0] for r in db.execute("SELECT image FROM account_image_refs WHERE user_id=?", (acct["id"],))}
                        if not needed <= refs:
                            return self.share_json(400, {"message": "Some artwork has not finished uploading. Try again."})
                    new_rev = cur_rev + 1
                    serialized = json.dumps(state, ensure_ascii=True)
                    db.execute(
                        "INSERT INTO account_state (user_id, revision, updated, data) VALUES (?,?,?,?) "
                        "ON CONFLICT(user_id) DO UPDATE SET revision=excluded.revision, updated=excluded.updated, data=excluded.data",
                        (acct["id"], new_rev, now, serialized),
                    )
                    prune_account_data(db, user_id=acct["id"], keep_hashes=needed)
                return self.share_json(200, {"revision": new_rev, "updated": now, "deckCount": len(state["decks"])})

            return self.share_json(404, {"message": "Account endpoint not found."})
        except (BrokenPipeError, ConnectionResetError):
            return
        except sqlite3.Error as err:
            sys.stderr.write(f"[proxypress] account_api {route}: {type(err).__name__}: {err}\n")
            return self.share_json(503, {"message": "Could not access account storage. Try again."})

    def share_api(self, route):
        try:
            if self.command in ("GET", "HEAD") and route == "/shares":
                with share_db() as db:
                    rows = db.execute(
                        "SELECT id, created, COALESCE(name, json_extract(document, '$.deck.name'), 'Shared deck') "
                        "FROM shares WHERE document IS NOT NULL ORDER BY created DESC"
                    ).fetchall()
                items = [{"id": token, "created": created, "name": str(name or "Shared deck")[:300]} for token, created, name in rows]
                return self.share_json(200, {"shares": items, "publicUrl": PUBLIC_URL})
            if not self._same_origin():
                return self.share_json(403, {"message": "Open Proxy Press on this server to create or remove links."})
            match = None
            if route != "/shares":
                match = re.fullmatch(r"/shares/(" + SHARE_TOKEN + r")(/images|/delete)?", route)
                if not match:
                    return self.share_json(404, {"message": "Share link not found."})
            upload = bool(match and match.group(2) == "/images")
            mime = self.headers.get("Content-Type", "").split(";")[0].lower() if upload else ""
            if upload and mime not in ("image/png", "image/jpeg", "image/gif", "image/bmp", "image/webp", "image/avif", "image/svg+xml"):
                return self.share_json(400, {"message": "Please choose valid card artwork."})
            if match:
                token, action = match.groups()
                with share_db() as db:
                    row = db.execute("SELECT document FROM shares WHERE id=?", (token,)).fetchone()
                if not row:
                    return self.share_json(404, {"message": "Share link not found."})
                if action != "/delete" and row[0] is not None:
                    return self.share_json(409, {"message": "This link is already ready. Create a new link to share changes."})
            body, err = self._read_body(MAX_UPSTREAM if upload else MAX_BODY * 4, "This image or deck is too large to share.")
            if err:
                return self.share_json(*err)
            length = len(body)
            result = None
            with share_lock, share_db() as db:
                if route == "/shares" and self.command == "POST":
                    prune_shares(db)
                    published = db.execute("SELECT COUNT(*) FROM shares WHERE document IS NOT NULL").fetchone()[0]
                    drafts = db.execute("SELECT COUNT(*) FROM shares WHERE document IS NULL").fetchone()[0]
                    if published >= 1000:
                        result = (409, {"message": "Remove an old share link before creating another."})
                    elif drafts >= 500:
                        result = (409, {"message": "Too many unfinished share uploads in progress. Try again later."})
                    else:
                        token = base64.urlsafe_b64encode(os.urandom(24)).decode()
                        db.execute("INSERT INTO shares (id, created, document, name) VALUES (?,?,NULL,NULL)", (token, int(time.time())))
                        result = (201, {"id": token})
                else:
                    token, action = match.groups()
                    row = db.execute("SELECT document FROM shares WHERE id=?", (token,)).fetchone()
                    if not row:
                        result = (404, {"message": "Share link not found."})
                    elif action == "/delete":
                        db.execute("DELETE FROM shares WHERE id=?", (token,))
                        prune_shares(db)
                        result = (200, {"removed": True})
                    elif row[0] is not None:
                        result = (409, {"message": "This link is already ready. Create a new link to share changes."})
                    elif upload:
                        if not body or not art_image(mime, body):
                            result = (400, {"message": "Please choose valid card artwork."})
                        else:
                            digest = hashlib.sha256(body).hexdigest()
                            linked = db.execute("SELECT 1 FROM share_refs WHERE share=? AND image=?", (token, digest)).fetchone()
                            deck_bytes = db.execute("SELECT COALESCE(SUM(size),0) FROM share_images JOIN share_refs ON image=hash WHERE share=?", (token,)).fetchone()[0]
                            if not linked and deck_bytes + length > SHARE_DECK_BYTES:
                                result = (413, {"message": "This deck exceeds the per-deck artwork limit. Split it into smaller decks."})
                            else:
                                full = False
                                if not db.execute("SELECT 1 FROM share_images WHERE hash=?", (digest,)).fetchone():
                                    used = db.execute("SELECT COALESCE(SUM(size),0) FROM share_images").fetchone()[0]
                                    if used + length > SHARE_BYTES:
                                        result = (507, {"message": "Share storage is full. Remove an old share link and try again."})
                                        full = True
                                    else:
                                        db.execute("INSERT INTO share_images (hash, mime, data, size) VALUES (?,?,?,?)", (digest, mime, body, length))
                                if not full:
                                    db.execute("INSERT OR IGNORE INTO share_refs (share, image) VALUES (?,?)", (token, digest))
                                    result = (200, {"hash": digest})
                    else:
                        try:
                            doc = json.loads(body)
                        except (ValueError, UnicodeError):
                            doc = None
                        if not valid_share_document(doc):
                            result = (400, {"message": "This shared deck is incomplete or too large."})
                        else:
                            needed = set(doc["images"].values())
                            refs = {r[0] for r in db.execute("SELECT image FROM share_refs WHERE share=?", (token,))}
                            if not needed <= refs:
                                result = (400, {"message": "Some artwork has not finished uploading. Try again."})
                            else:
                                unused = refs - needed
                                if unused:
                                    db.executemany("DELETE FROM share_refs WHERE share=? AND image=?", [(token, h) for h in unused])
                                share_name = str(doc["deck"].get("name", "Shared deck"))[:300]
                                db.execute("UPDATE shares SET document=?, name=? WHERE id=?", (json.dumps(doc, ensure_ascii=True), share_name, token))
                                if unused:
                                    prune_shares(db)
                                result = (200, {"id": token, "path": "/share/" + token, "publicUrl": PUBLIC_URL})
            return self.share_json(*result)
        except (BrokenPipeError, ConnectionResetError):
            return
        except sqlite3.Error:
            return self.share_json(507, {"message": "Could not save this share. Check the server's storage and try again."})

    def art_api(self, route):
        query = urllib.parse.parse_qs(urllib.parse.urlsplit(self.path).query)
        match = re.fullmatch(r"/art/([1-9][0-9]{0,12})/(image|thumb|delete)", route)
        try:
            if self.command in ("GET", "HEAD"):
                with share_db() as db:
                    if route == "/art":
                        q = art_name(query.get("q", [""])[0][:300])
                        kind = query.get("kind", ["CARD"])[0]
                        rows = db.execute("SELECT a.id,a.name,a.face,a.bleed,s.size FROM instance_art a JOIN share_images s ON a.image=s.hash WHERE instr(a.search,?)>0 AND a.kind=? ORDER BY a.created DESC,a.id DESC LIMIT 30", (q, kind)).fetchall() if q else []
                        return self.share_json(200, {"art": [{"id": i, "name": name, "face": face, "bleed": bleed, "size": size} for i, name, face, bleed, size in rows]})
                    if match and match[2] in ("image", "thumb"):
                        row = db.execute(
                            "SELECT s.hash, s.mime, s.data, a.thumb IS NOT NULL "
                            "FROM instance_art a JOIN share_images s ON s.hash=CASE WHEN ?='thumb' THEN COALESCE(a.thumb,a.image) ELSE a.image END "
                            "WHERE a.id=?", (match[2], int(match[1]))
                        ).fetchone()
                        if row:
                            img_hash, mime, data, has_thumb = row
                            etag = f'"{img_hash}"'
                            cache_ctl = "private, no-cache" if (match[2] == "thumb" and not has_thumb) else "private, max-age=2592000, immutable"
                            return self.send(200, data, mime, [("ETag", etag), ("Cache-Control", cache_ctl), ("Content-Security-Policy", "default-src 'none'; sandbox")])
                return self.share_json(404, {"message": "Artwork not found."})
            if not self._same_origin():
                return self.share_json(403, {"message": "Open Proxy Press on this server to share artwork."})
            if match and match[2] == "delete":
                body, err = self._read_body(256 * 1024, "Request body too large.")
                if err:
                    return self.share_json(*err)
                with share_lock, share_db() as db:
                    cur = db.execute("DELETE FROM instance_art WHERE id=?", (int(match[1]),))
                    if not cur.rowcount:
                        return self.share_json(404, {"message": "Artwork not found."})
                    prune_shares(db)
                return self.share_json(200, {"removed": True})
            is_thumb = bool(match and match[2] == "thumb")
            if route != "/art" and not is_thumb:
                return self.share_json(404, {"message": "Artwork not found."})
            mime = self.headers.get("Content-Type", "").split(";")[0].lower()
            if mime not in ("image/png", "image/jpeg", "image/gif", "image/bmp", "image/webp", "image/avif", "image/svg+xml"):
                return self.share_json(400, {"message": "Choose valid card artwork."})
            card = None
            face = ""
            bleed = 0.0
            if route == "/art":
                card_id = query.get("card", [""])[0]
                if not re.fullmatch(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}", card_id):
                    return self.share_json(400, {"message": "Choose a card match before sharing this artwork."})
                try:
                    index = int(query.get("face", ["0"])[0])
                    bleed = float(query.get("bleed", ["0"])[0])
                except ValueError:
                    index, bleed = -1, -1.0
                if index < 0 or not 0 <= bleed <= 20:
                    return self.share_json(400, {"message": "Choose a valid card face and bleed."})
                card = cache_get(ident_key({"id": card_id}), CARD_TTL)
                if not isinstance(card, dict):
                    status, card = scryfall("/cards/" + card_id)
                    if status >= 500:
                        return self.share_json(503, {"message": "Could not reach Scryfall to verify this card."})
                    if status != 200 or not isinstance(card, dict) or card.get("id") != card_id:
                        return self.share_json(400, {"message": "This card match could not be verified. Try another printing."})
                    cache_put(ident_key({"id": card_id}), card)
                faces = [card] if card.get("image_uris") else (card.get("card_faces") or [])
                if not 0 <= index < len(faces):
                    return self.share_json(400, {"message": "Choose a valid card face and bleed."})
                face = faces[index].get("name", card.get("name", ""))
            else:
                with share_db() as db:
                    if not db.execute("SELECT 1 FROM instance_art WHERE id=?", (int(match[1]),)).fetchone():
                        return self.share_json(404, {"message": "Artwork not found."})
            limit = 256 * 1024 if is_thumb else MAX_UPSTREAM
            limit_msg = "Thumbnail must be 256 KB or smaller." if is_thumb else "Artwork must be 20 MB or smaller."
            body, err = self._read_body(limit, limit_msg)
            if err:
                return self.share_json(*err)
            if not body or not art_image(mime, body):
                return self.share_json(400, {"message": "Choose valid card artwork."})
            length = len(body)
            digest = hashlib.sha256(body).hexdigest()
            with share_lock, share_db() as db:
                if card:
                    oracle = card.get("oracle_id") or card["id"]
                    duplicate = db.execute("SELECT id FROM instance_art WHERE image=? AND oracle=? AND face=?", (digest, oracle, face)).fetchone()
                    if not duplicate and db.execute("SELECT COUNT(*) FROM instance_art").fetchone()[0] >= 100000:
                        return self.share_json(409, {"message": "Remove an old upload before adding more shared artwork."})
                old_thumb = None
                if is_thumb:
                    trow = db.execute("SELECT thumb FROM instance_art WHERE id=?", (int(match[1]),)).fetchone()
                    if not trow:
                        return self.share_json(404, {"message": "Artwork not found."})
                    old_thumb = trow[0]
                if not db.execute("SELECT 1 FROM share_images WHERE hash=?", (digest,)).fetchone():
                    used = db.execute("SELECT COALESCE(SUM(size),0) FROM share_images").fetchone()[0]
                    if used + length > SHARE_BYTES:
                        return self.share_json(507, {"message": "Artwork storage is full. Remove old shared decks or uploaded art."})
                    db.execute("INSERT INTO share_images (hash, mime, data, size) VALUES (?,?,?,?)", (digest, mime, body, length))
                if card:
                    kind = "TOKEN" if re.search(r"token|emblem", card.get("layout", "")) else "CARD"
                    db.execute("INSERT INTO instance_art (image,card,oracle,name,face,kind,search,bleed,created) VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(image,oracle,face) DO NOTHING", (digest, card["id"], oracle, card["name"], face, kind, art_name(face), bleed, int(time.time())))
                    art_id = db.execute("SELECT id FROM instance_art WHERE image=? AND oracle=? AND face=?", (digest, oracle, face)).fetchone()[0]
                else:
                    art_id = int(match[1])
                    db.execute("UPDATE instance_art SET thumb=? WHERE id=?", (digest, art_id))
                    if old_thumb and old_thumb != digest:
                        prune_shares(db)
            return self.share_json(200, {"id": art_id})
        except (BrokenPipeError, ConnectionResetError):
            return
        except urllib.error.URLError as err:
            sys.stderr.write(f"[proxypress] art_api {route}: {type(err).__name__}: {err}\n")
            return self.share_json(503, {"message": "Could not reach Scryfall to verify this card."})
        except sqlite3.Error as err:
            sys.stderr.write(f"[proxypress] art_api {route}: {type(err).__name__}: {err}\n")
            return self.share_json(503, {"message": "Could not save or search shared artwork."})

    def public_share(self, route):
        if route.startswith("/share/assets/"):
            rel = urllib.parse.unquote(route[len("/share/assets/"):])
            if is_bundled_asset(rel):
                self.path = route[len("/share"):]
                return True
            self.send(404, b"Not found", "text/plain")
            return False
        match = re.fullmatch(r"/share/(" + SHARE_TOKEN + r")(?:/(.*))?", route)
        if not match:
            return None
        token, path = match.groups()
        try:
            doc = shared_document(token)
            if doc is None:
                self.send(404, b"This share link was removed or is not ready.", "text/plain")
                return False
            if path == "deck.json":
                etag = f'"{hashlib.sha256(doc.encode()).hexdigest()[:16]}"'
                self.send(200, doc.encode(), "application/json", [("ETag", etag), ("Cache-Control", "public, max-age=60"), ("Access-Control-Allow-Origin", "*")])
                return False
            if path and re.fullmatch(r"images/[a-f0-9]{64}", path):
                with share_db() as db:
                    image = db.execute("SELECT mime,data FROM share_images JOIN share_refs ON image=hash WHERE share=? AND hash=?", (token, path[7:])).fetchone()
                if image:
                    etag = f'"{path[7:]}"'
                    self.send(200, image[1], image[0], [("ETag", etag), ("Cache-Control", "public, max-age=31536000, immutable"), ("Content-Security-Policy", "default-src 'none'; sandbox"), ("Access-Control-Allow-Origin", "*"), ("Cross-Origin-Resource-Policy", "cross-origin")])
                else:
                    self.send(404, b"Image not found", "text/plain")
                return False
            allowed = not path or path == "deck" or path.startswith(("assets/", "mpc/", "sf/", "sym/", "suggest/"))
            if not allowed:
                self.send(404, b"Not found", "text/plain")
                return False
            self.path = "/" + (path or "") + ("?" + self.path.split("?", 1)[1] if "?" in self.path else "")
            return True
        except sqlite3.Error:
            self.share_json(503, {"message": "Shared decks are temporarily unavailable. Try again."})
            return False

    def login(self):
        if not self._same_origin():
            return self.send(403, b"Cross-origin login rejected", "text/plain")
        ip = self.client_ip()
        if too_many_failures(ip):
            return self.login_page(429, '<p class="err" role="alert">Too many wrong passwords. Try again in 15 minutes.</p>')
        try:
            length = int(self.headers.get("Content-Length") or 0)
        except ValueError:
            length = -1
        if not 0 <= length <= 4096:
            self.close_connection = True
            return self.send(413, b"Too large", "text/plain")
        raw, err = self._read_exact_deadline(length, BODY_READ_TIMEOUT)
        if err == "timeout":
            return self.send(408, b"Request timed out", "text/plain")
        if err == "incomplete":
            return self.send(400, b"Incomplete request", "text/plain")
        form = urllib.parse.parse_qs(raw.decode("utf-8", "replace"))
        given = form.get("password", [""])[0]
        if hmac.compare_digest(given.encode(), PASSWORD.encode()):
            secure = "; Secure" if self.https() else ""
            remember = True if "remember_present" not in form else form.get("remember", [""])[0] == "1"
            if remember:
                token = make_session(days=SESSION_DAYS)
                cookie = f"{COOKIE}={token}; Max-Age={SESSION_DAYS * 86400}; Path=/; HttpOnly; SameSite=Lax{secure}"
            else:
                token = make_session(hours=ACCOUNT_SESSION_HOURS)
                cookie = f"{COOKIE}={token}; Path=/; HttpOnly; SameSite=Lax{secure}"
            return self.send(303, b"", "text/plain", [("Location", "/"), ("Set-Cookie", cookie)])
        record_failure(ip)
        self.login_page(401, '<p class="err" role="alert">Wrong password.</p>')

    def logout(self):
        if not self._same_origin():
            return self.send(403, b"Cross-origin logout rejected", "text/plain")
        secure = "; Secure" if self.https() else ""
        return self.send(303, b"", "text/plain", [("Location", "/"), ("Set-Cookie", f"{COOKIE}=; Max-Age=0; Path=/; HttpOnly; SameSite=Lax{secure}")])

    def relay(self, method):
        path = self.path[len("/mpc/"):]
        if path.split("?")[0] not in ALLOWED:
            return self.send(404, b'{"name":"Not found","message":"Endpoint not relayed"}', "application/json")
        body = None
        if method == "POST":
            try:
                length = int(self.headers.get("Content-Length") or 0)
            except ValueError:
                length = -1
            if not 0 <= length <= MAX_BODY:
                self.close_connection = True
                return self.send(413, b'{"name":"Too large","message":"Request body too large"}', "application/json")
            body, err = self._read_exact_deadline(length, BODY_READ_TIMEOUT)
            if err == "timeout":
                return self.send(408, b'{"name":"Timeout","message":"Request body timed out"}', "application/json")
            if err == "incomplete":
                return self.send(400, b'{"name":"Bad request","message":"Incomplete request body"}', "application/json")
        key = "mpc:" + method + ":" + path + ":" + hashlib.sha256(body or b"").hexdigest()
        hit = cache_get(key, MPC_TTL)
        if hit is not None:
            extra = [("Cache-Control", "private, max-age=86400"), ("ETag", f'"{hashlib.sha256(hit.encode()).hexdigest()[:16]}"')] if method == "GET" else []
            return self.send(200, hit.encode(), "application/json", extra)

        def _fetch_mpc():
            cached = cache_get(key, MPC_TTL)
            if cached is not None:
                return 200, cached.encode()
            req = urllib.request.Request(UPSTREAM + path, data=body, method=method, headers={
                "Content-Type": "application/json", "Accept": "application/json", "User-Agent": "ProxyPress/1.0"})
            try:
                with _urlopen(req, timeout=60) as r:
                    data = _read_upstream(r, MAX_UPSTREAM)
                    if r.status == 200:
                        cache_put(key, data.decode("utf-8", "replace"))
                    return r.status, data
            except ValueError:
                return 502, b'{"name":"Relay error","message":"Response too large"}'
            except urllib.error.HTTPError as e:
                with e:
                    err_body = e.read(64 * 1024)
                try:
                    json.loads(err_body)
                except (ValueError, UnicodeError):
                    err_body = json.dumps({"name": "Relay error", "message": f"mpcfill.com returned HTTP {e.code}"}).encode()
                return e.code, err_body

        try:
            status, data = singleflight(key, _fetch_mpc)
            extra = [("Cache-Control", "private, max-age=86400"), ("ETag", f'"{hashlib.sha256(data).hexdigest()[:16]}"')] if method == "GET" and status == 200 else []
            self.send(status, data, "application/json", extra)
        except Exception:
            self.send(502, b'{"name":"Relay error","message":"Could not reach mpcfill.com"}', "application/json")

    def deck(self):
        url = urllib.parse.parse_qs(urllib.parse.urlsplit(self.path).query).get("u", [""])[0].strip()
        m = re.match(r"https?://(?:www\.)?(moxfield|archidekt)\.com/decks/([A-Za-z0-9_-]{1,40})(?:[/?#]|$)", url)
        if not m:
            return self.send(400, b'{"message":"Paste a Moxfield or Archidekt deck link"}', "application/json")
        site, deck_id = m.groups()
        key = f"deck:v2:{site}:{deck_id}"
        hit = cache_get(key, DECK_TTL)
        if hit is not None:
            body = hit.encode() if isinstance(hit, str) else json.dumps(hit).encode()
            return self.send(200, body, "application/json", [("Cache-Control", "private, max-age=300")])
        api = f"https://api2.moxfield.com/v2/decks/all/{deck_id}" if site == "moxfield" else f"https://archidekt.com/api/decks/{deck_id}/"

        def _fetch_deck():
            cached = cache_get(key, DECK_TTL)
            if cached is not None:
                return 200, (cached.encode() if isinstance(cached, str) else json.dumps(cached).encode())
            try:
                with _urlopen(urllib.request.Request(api, headers={"Accept": "application/json", "User-Agent": "ProxyPress/1.0"}), timeout=30) as r:
                    j = json.loads(_read_upstream(r, MAX_UPSTREAM))
            except urllib.error.HTTPError as e:
                with e:
                    pass
                msg = "Deck not found or not public" if e.code in (403, 404) else f"{site.title()} returned {e.code}"
                return 502, json.dumps({"message": msg}).encode()
            except Exception:
                return 502, json.dumps({"message": f"Could not reach {site.title()}"}).encode()
            line = lambda q, n, st, cn: f"{q} {n}" + (f" ({st.upper()}) {cn}" if isinstance(st, str) and st and cn else "")
            lines, rows = [], []
            def add(qty, name, st, cn, section):
                if not isinstance(name, str) or not name.strip():
                    return
                source = line(qty, name, st, cn)
                lines.append(source)
                rows.append({"sourceLine": source, "section": section})
            if site == "moxfield":
                for board in ("commanders", "companions", "signatureSpells", "mainboard", "sideboard", "attractions", "stickers", "contraptions"):
                    board_data = j.get(board)
                    if not isinstance(board_data, dict):
                        continue
                    for v in board_data.values():
                        if not isinstance(v, dict):
                            continue
                        c = v.get("card") or {}
                        add(v.get("quantity", 1), c.get("name", ""), c.get("set", ""), c.get("cn", ""), board)
            else:
                skip = {c.get("name") for c in j.get("categories") or [] if isinstance(c, dict) and not c.get("includedInDeck") and c.get("name") != "Sideboard"}
                for v in j.get("cards") or []:
                    if not isinstance(v, dict):
                        continue
                    cats = v.get("categories") or []
                    if any(cat in skip for cat in cats):
                        continue
                    c = v.get("card") or {}
                    name = (c.get("oracleCard") or {}).get("name") or c.get("name") or ""
                    add(v.get("quantity", 1), name, (c.get("edition") or {}).get("editioncode", ""), c.get("collectorNumber", ""), ", ".join(cat for cat in cats if isinstance(cat, str)))
            out = json.dumps({"name": j.get("name", ""), "text": "\n".join(lines), "version": 2, "rows": rows}).encode()
            cache_put(key, out.decode("utf-8", "replace"))
            return 200, out

        status, out = singleflight(key, _fetch_deck)
        extra = [("Cache-Control", "private, max-age=300")] if status == 200 else []
        self.send(status, out, "application/json", extra)

    def suggestions(self, slug):
        if not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,159}", slug):
            return self.send(404, b"Not found", "text/plain")
        key = "suggest:" + slug
        hit = cache_get(key, SEARCH_TTL)
        if hit is not None:
            body = json.dumps(hit).encode()
            return self.send(200, body, "application/json", [("Cache-Control", "private, max-age=86400"), ("ETag", f'"{hashlib.sha256(body).hexdigest()[:16]}"')])

        def _fetch_suggestions():
            cached = cache_get(key, SEARCH_TTL)
            if cached is not None:
                return 200, json.dumps(cached).encode()
            try:
                req = urllib.request.Request(f"https://json.edhrec.com/pages/cards/{slug}.json", headers={"Accept": "application/json", "User-Agent": "ProxyPress/1.0"})
                with _urlopen(req, timeout=20) as r:
                    body = _read_upstream(r, 2 * 1024 * 1024)
                data = json.loads(body)
                cards = {}
                def add(name, score, kind):
                    if isinstance(name, str) and 0 < len(name) <= 300 and name not in cards:
                        cards[name] = {"name": name, "score": score, "kind": kind}
                for i, name in enumerate(data.get("similar", [])[:24]):
                    add(name, 80 - i, "Similar card")
                for group in data.get("container", {}).get("json_dict", {}).get("cardlists", []):
                    base = {"highliftcards": 60, "topcards": 30}.get(group.get("tag"))
                    if base:
                        for i, card in enumerate(group.get("cardviews", [])[:20]):
                            add(card.get("name"), base - i, "Often played together")
                result = {"cards": list(cards.values())[:64]}
                cache_put(key, result)
                return 200, json.dumps(result).encode()
            except urllib.error.HTTPError as e:
                with e:
                    pass
                if e.code == 404:
                    result = {"cards": []}
                    cache_put(key, result)
                    return 200, json.dumps(result).encode()
            except Exception:
                pass
            return 502, b'{"message":"Suggestions are unavailable right now"}'

        status, out = singleflight(key, _fetch_suggestions)
        extra = [("Cache-Control", "private, max-age=86400"), ("ETag", f'"{hashlib.sha256(out).hexdigest()[:16]}"')] if status == 200 else []
        self.send(status, out, "application/json", extra)

    def sf(self, method):
        try:
            self.sf_cached(method)
        except Exception:
            self.send(502, b"Could not reach Scryfall", "text/plain")

    def sf_cached(self, method):
        path = self.path[len("/sf"):]
        route = path.split("?")[0]
        if method == "POST":
            if route != "/cards/collection":
                return self.send(404, b'{"object":"error","details":"Not relayed"}', "application/json")
            try:
                length = int(self.headers.get("Content-Length") or 0)
            except ValueError:
                length = -1
            if not 0 < length <= MAX_BODY:
                self.close_connection = True
                return self.send(413 if length > MAX_BODY else 400, b'{"object":"error","details":"Bad identifiers"}', "application/json")
            raw, err = self._read_exact_deadline(length, BODY_READ_TIMEOUT)
            if err == "timeout":
                return self.send(408, b'{"object":"error","details":"Request body timed out"}', "application/json")
            if err == "incomplete":
                return self.send(400, b'{"object":"error","details":"Bad identifiers"}', "application/json")
            try:
                ids = json.loads(raw).get("identifiers")
            except (ValueError, AttributeError):
                ids = None
            if not isinstance(ids, list) or not 0 < len(ids) <= 75 or not all(isinstance(i, dict) for i in ids):
                return self.send(400, b'{"object":"error","details":"Bad identifiers"}', "application/json")
            status, j = collection(ids)
        else:
            if not re.fullmatch(r"/cards/(named|search|autocomplete|[0-9a-f-]{36})|/symbology", route):
                return self.send(404, b'{"object":"error","details":"Not relayed"}', "application/json")
            ttl = SEARCH_TTL if route in ("/cards/search", "/cards/autocomplete") else CARD_TTL
            ckey = "get:" + path
            j = cache_get(ckey, ttl)
            status = 200
            if j is None:
                def _fetch_sf():
                    cached = cache_get(ckey, ttl)
                    if cached is not None:
                        return 200, cached
                    st, res = scryfall(path)
                    if st == 200:
                        cache_put(ckey, res)
                    return st, res
                status, j = singleflight(ckey, _fetch_sf)
        # Scryfall answers "no cards match" with 404. Relay that as 200 carrying the
        # error object (its own "status" field keeps the 404), so an empty search is
        # not logged as a failed request; the page reads the status from the body.
        if status == 404 and isinstance(j, dict) and j.get("object") == "error":
            j = {**j, "status": j.get("status", 404)}
            status = 200
        body = json.dumps(j).encode()
        extra = []
        if status == 200 and method == "GET" and not (isinstance(j, dict) and j.get("object") == "error"):
            extra = [("Cache-Control", f"private, max-age={3600 if route in ('/cards/search', '/cards/autocomplete') else 86400}"),
                     ("ETag", f'"{hashlib.sha256(body).hexdigest()[:16]}"')]
        self.send(status, body, "application/json", extra)

    def serve_asset(self, route):
        if route == "/assets/manifest.json":
            body, etag = asset_manifest_data()
            return self.send(200, body, "application/json", [("ETag", etag), ("Cache-Control", "private, max-age=3600")])
        if route.startswith("/assets/"):
            full, ctype = asset_path(route)
            if not full:
                return self.send(404, b"Not found", "text/plain")
            try:
                stat = os.stat(full)
                etag = f'"{int(stat.st_mtime):x}-{stat.st_size:x}"'
                headers = [("ETag", etag), ("Cache-Control", "private, max-age=86400")]
                if _etag_matches(self.headers.get("If-None-Match"), etag):
                    return self.send_304(headers)
                if not ctype.startswith("application/javascript"):
                    headers.append(("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'"))
                with open(full, "rb") as f:
                    return self.send(200, f.read(), ctype, headers)
            except OSError:
                return self.send(404, b"Not found", "text/plain")
        return self.send(404, b"Not found", "text/plain")

    def do_GET(self):
        route = self.path.split("?")[0]
        cmd = getattr(self, "command", "GET")
        if not self._enforce_rate_limit(route, cmd):
            return
        if route == "/healthz":
            return self.send(200, b"ok", "text/plain")
        if route == "/og.png":
            body, etag = og_image_data()
            if body is not None:
                return self.send(200, body, "image/png", [("ETag", etag), ("Cache-Control", "public, max-age=86400"), ("Cross-Origin-Resource-Policy", "cross-origin")])
            return self.send(404, b"Not found", "text/plain")
        if route.startswith("/assets/") and is_bundled_asset(urllib.parse.unquote(route[len("/assets/"):])):
            return self.serve_asset(route)
        if route == "/logout":
            return self.send(405, b"Method not allowed", "text/plain", [("Allow", "POST")])
        public = self.public_share(route) if route.startswith("/share/") else None
        if public is False:
            return
        if not public and not self.signed_in():
            return self.refuse()
        route = self.path.split("?")[0]
        if route == "/art" or route.startswith("/art/"):
            return self.art_api(route)
        if route == "/shares":
            return self.share_api(route)
        if route == "/account" or route.startswith("/account/"):
            return self.account_api(route)
        if route.startswith("/mpc/"):
            if cmd == "HEAD":
                return self.send(405, b"Method not allowed", "text/plain", [("Allow", "GET, POST")])
            return self.relay("GET")
        if route == "/deck":
            if cmd == "HEAD":
                return self.send(405, b"Method not allowed", "text/plain", [("Allow", "GET")])
            try:
                return self.deck()
            except Exception:
                return self.send(502, b'{"message":"Could not read that deck"}', "application/json")
        if route.startswith("/sf/"):
            if cmd == "HEAD":
                return self.send(405, b"Method not allowed", "text/plain", [("Allow", "GET, POST")])
            return self.sf("GET")
        if route.startswith("/suggest/"):
            if cmd == "HEAD":
                return self.send(405, b"Method not allowed", "text/plain", [("Allow", "GET")])
            return self.suggestions(route[len("/suggest/"):])
        if route.startswith("/sym/"):
            name = route[len("/sym/"):]
            if not re.fullmatch(r"index\.json|[A-Z0-9]{1,12}\.svg", name):
                return self.send(404, b"Not found", "text/plain")
            try:
                body = symbol(name)
            except Exception:
                return self.send(502, b"Could not reach Scryfall", "text/plain")
            etag = f'"{hashlib.sha256(body).hexdigest()[:16]}"'
            if name == "index.json":
                return self.send(200, body, "application/json", [("ETag", etag), ("Cache-Control", "private, max-age=86400")])
            return self.send(200, body, "image/svg+xml", [("ETag", etag), ("Cache-Control", "private, max-age=2592000, immutable"), ("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")])
        if route == "/assets/manifest.json" or route.startswith("/assets/"):
            return self.serve_asset(route)
        if route in ("/", "/proxy-press.html"):
            try:
                body, csp, etag = page_response(self.headers.get("Host", ""), self.https(), self.preview_tags)
            except OSError:
                return self.send(500, b"Error loading proxy-press.html", "text/plain")
            return self.send(200, body, "text/html; charset=utf-8", [("Content-Security-Policy", csp), ("Cache-Control", "no-cache"), ("ETag", etag)])
        self.send(404, b"Not found", "text/plain")

    do_HEAD = do_GET

    def do_POST(self):
        self._body_consumed = False
        route = self.path.split("?")[0]
        if not self._enforce_rate_limit(route, "POST"):
            return
        if route == "/login" and PASSWORD:
            return self.login()
        if route == "/logout":
            return self.logout()
        public = None
        if re.fullmatch(r"/share/" + SHARE_TOKEN + r"/(mpc|sf)/.*", route):
            public = self.public_share(route)
            if public is False:
                return
            route = self.path.split("?")[0]
        if not public and not self.signed_in():
            return self.refuse()
        if route == "/art" or route.startswith("/art/"):
            return self.art_api(route)
        if route == "/shares" or route.startswith("/shares/"):
            return self.share_api(route)
        if route == "/account" or route.startswith("/account/"):
            return self.account_api(route)
        if route.startswith("/mpc/"):
            return self.relay("POST")
        if route.startswith("/sf/"):
            return self.sf("POST")
        self.send(405, b"Method not allowed", "text/plain")

    def log_message(self, fmt, *args):
        if not self.path.startswith(("/mpc/2/sources", "/healthz")):
            sys.stderr.write("%s %s\n" % (self.client_ip(), fmt % args))


if __name__ == "__main__":
    if len(sys.argv) > 1:
        PORT = int(sys.argv[1])
    err = validate_public_url(PUBLIC_URL)
    if err:
        sys.exit(err)
    if AUTH and ":" not in AUTH:
        sys.exit("BASIC_AUTH must look like user:password")
    if PASSWORD and AUTH:
        print("Both PASSWORD and BASIC_AUTH are set; PASSWORD takes precedence.", flush=True)
    if HOST not in LOCAL_HOSTS and not (AUTH or PASSWORD):
        print("No login set: anyone who can reach this address can use it. Set PASSWORD to require one.", flush=True)
    get_secret()
    server = Server((HOST, PORT), Handler)
    def _handle_sigterm(*_):
        threading.Thread(target=server.shutdown, daemon=True).start()
    signal.signal(signal.SIGTERM, _handle_sigterm)
    url = f"http://{'localhost' if HOST in LOCAL_HOSTS + ('0.0.0.0', '') else HOST}:{PORT}/"
    mode = " (password page)" if PASSWORD else " (login required)" if AUTH else ""
    print(f"Proxy Press running at {url}{mode}  (Ctrl+C to stop)", flush=True)
    if not os.environ.get("NO_BROWSER"):
        try:
            webbrowser.open(url)
        except Exception:
            pass
    try:
        server.serve_forever()
    except (KeyboardInterrupt, SystemExit):
        pass
    finally:
        server.server_close()
