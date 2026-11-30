#!/usr/bin/env python3
"""Regression checks for backend security, concurrency, caching, and SQLite behavior."""
import base64
import hashlib
import http.client
import importlib.util
import io
import json
import os
from pathlib import Path
import sqlite3
import tempfile
import threading
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parent.parent
PNG = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII="
)
PNG2 = PNG + b"\x00"


def load_server(env_overrides):
    saved = {k: os.environ.get(k) for k in env_overrides}
    os.environ.update(env_overrides)
    try:
        spec = importlib.util.spec_from_file_location("pp_audit_mod", ROOT / "proxy-press-server.py")
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        mod.Handler.log_message = lambda *a: None
        return mod
    finally:
        for k, v in saved.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v


def req(port, method, path, body=None, headers=None):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
    h = dict(headers or {})
    if body is not None and not isinstance(body, bytes):
        body = json.dumps(body).encode()
        h.setdefault("Content-Type", "application/json")
    conn.request(method, path, body, h)
    r = conn.getresponse()
    data = r.read()
    hdrs = {k.lower(): v for k, v in r.getheaders()}
    conn.close()
    return r.status, hdrs, data


def main():
    checks = 0

    def check(ok, label):
        nonlocal checks
        checks += 1
        assert ok, label

    with tempfile.TemporaryDirectory(prefix="pp-audit-") as tmp:
        cache = Path(tmp) / "cache"
        assets = Path(tmp) / "assets"
        (assets / "fonts").mkdir(parents=True)
        (assets / "fonts" / "Test.ttf").write_bytes(b"fontbytes")
        frame_dir = assets / "frames" / "test.mse-style"
        frame_dir.mkdir(parents=True)
        style_path = frame_dir / "style"
        style_path.write_text("v1")

        # Seed a legacy SQLite DB (missing size and name columns) to verify auto-migration.
        cache.mkdir(parents=True)
        with sqlite3.connect(cache / "shares.sqlite3") as db:
            db.execute("CREATE TABLE shares (id TEXT PRIMARY KEY, created INTEGER NOT NULL, document TEXT)")
            db.execute("CREATE TABLE share_images (hash TEXT PRIMARY KEY, mime TEXT NOT NULL, data BLOB NOT NULL)")
            db.execute("CREATE TABLE share_refs (share TEXT REFERENCES shares(id) ON DELETE CASCADE, image TEXT REFERENCES share_images(hash), PRIMARY KEY(share,image))")
            db.execute("CREATE TABLE instance_art (id INTEGER PRIMARY KEY, image TEXT REFERENCES share_images(hash), thumb TEXT REFERENCES share_images(hash), card TEXT NOT NULL, oracle TEXT NOT NULL, name TEXT NOT NULL, face TEXT NOT NULL, kind TEXT NOT NULL, search TEXT NOT NULL, bleed REAL NOT NULL, created INTEGER NOT NULL, UNIQUE(image,oracle,face))")
            h_legacy = hashlib.sha256(PNG).hexdigest()
            db.execute("INSERT INTO share_images VALUES (?,?,?)", (h_legacy, "image/png", PNG))
            doc = json.dumps({"app": "proxy-press", "version": 1, "type": "linked-deck", "deck": {"name": "Legacy Deck", "entries": [{"qty": 1, "faces": [{"custom": "a"}]}]}, "settings": {}, "images": {"a": h_legacy}})
            db.execute("INSERT INTO shares VALUES (?,?,?)", ("A" * 32, int(time.time()), doc))
            db.execute("INSERT INTO share_refs VALUES (?,?)", ("A" * 32, h_legacy))

        # 1. Password-protected server with default TRUST_PROXY=""
        app = load_server({
            "CACHE": str(cache),
            "ASSETS": str(assets),
            "PASSWORD": "secret",
            "BASIC_AUTH": "",
            "PUBLIC_URL": "",
            "TRUST_PROXY": "",
            "SHARE_STORAGE_MB": "5",
            "SHARE_DECK_MB": "2",
        })
        check(app.SECRET is None, "importing module does not eagerly write session.key")
        check(not (cache / "session.key").exists(), "session.key not created at import time")

        card_id = "11111111-1111-4111-8111-111111111111"
        null_faces_id = "22222222-2222-4222-8222-222222222222"
        app.scryfall = lambda path, body=None: (
            (200, {"id": card_id, "oracle_id": card_id, "name": "Sol Ring", "layout": "normal", "image_uris": {"png": "x"}})
            if path.endswith(card_id)
            else (200, {"id": null_faces_id, "oracle_id": null_faces_id, "name": "Null Faces", "layout": "normal", "card_faces": None})
            if path.endswith(null_faces_id)
            else (404, {"object": "error"})
        )

        srv = app.Server(("127.0.0.1", 0), app.Handler)
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            port = srv.server_port
            # Auth protection on private assets vs bundled assets
            check(req(port, "GET", "/assets/manifest.json")[0] == 401, "private /assets/manifest.json requires auth")
            check(req(port, "GET", "/assets/fonts/Test.ttf")[0] == 401, "private /assets/fonts requires auth")
            check(req(port, "GET", "/share/assets/manifest.json")[0] == 404, "/share/assets/manifest.json rejected without token")
            check(req(port, "GET", "/assets/vendor/jspdf.umd.min.js")[0] == 200, "bundled jsPDF stays public")
            check(req(port, "GET", "/share/assets/vendor/jspdf.umd.min.js")[0] == 200, "bundled /share/assets jsPDF stays public")

            # Proxy header spoofing ignored when TRUST_PROXY=""
            st, hdrs, _ = req(port, "POST", "/login", b"password=secret", {
                "Content-Type": "application/x-www-form-urlencoded",
                "X-Forwarded-Proto": "https",
                "CF-Connecting-IP": "1.2.3.4",
                "X-Forwarded-For": "5.6.7.8",
            })
            check(st == 303 and "Secure" not in hdrs.get("set-cookie", ""), "X-Forwarded-Proto ignored without TRUST_PROXY")
            cookie = hdrs["set-cookie"].split(";")[0]
            auth_h = {"Cookie": cookie}

            # CSP removes obsolete cdnjs.cloudflare.com
            st, hdrs, _ = req(port, "GET", "/", headers=auth_h)
            check(st == 200 and "cdnjs.cloudflare.com" not in hdrs.get("content-security-policy", ""), "CSP does not whitelist cdnjs")

            # Host header cache thrashing prevented
            app.page_cache.clear()
            for idx in range(15):
                req(port, "GET", "/", headers={**auth_h, "Host": f"evil host {idx}!@"})
            check(len(app.page_cache) == 1, "invalid Host headers collapse to single page_cache entry")

            # Legacy DB migration & GET /shares
            st, _, raw = req(port, "GET", "/shares", headers=auth_h)
            shares = json.loads(raw)["shares"]
            check(st == 200 and shares[0]["name"] == "Legacy Deck", "legacy DB migrates and extracts deck name")
            with sqlite3.connect(cache / "shares.sqlite3") as db:
                sz = db.execute("SELECT size FROM share_images WHERE hash=?", (h_legacy,)).fetchone()[0]
                check(sz == len(PNG), "legacy share_images.size backfilled")

            # Logout via POST only + CSRF check
            check(req(port, "GET", "/logout", headers=auth_h)[0] == 405, "GET /logout returns 405")
            check(req(port, "HEAD", "/logout", headers=auth_h)[0] == 405, "HEAD /logout returns 405")
            check(req(port, "POST", "/logout", b"", {**auth_h, "Origin": "https://evil.example"})[0] == 403, "cross-origin POST /logout rejected")
            st, hdrs, _ = req(port, "POST", "/logout", b"", auth_h)
            check(st == 303 and "Max-Age=0" in hdrs.get("set-cookie", ""), "same-origin POST /logout clears cookie")

            # HEAD on upstream relay endpoints returns 405 without upstream call
            for p in ("/sf/cards/named?exact=Sol+Ring", "/mpc/2/sources/", "/deck?u=https://moxfield.com/decks/x", "/suggest/sol-ring"):
                check(req(port, "HEAD", p, headers=auth_h)[0] == 405, f"HEAD {p} returns 405")

            # Art thumb cache headers & ETag evolution + weak ETag 304
            st, _, raw = req(port, "POST", f"/art?card={card_id}", PNG, {**auth_h, "Content-Type": "image/png"})
            check(st == 200, "art upload succeeds")
            art_id = json.loads(raw)["id"]
            st, hdrs, _ = req(port, "GET", f"/art/{art_id}/thumb", headers=auth_h)
            check(st == 200 and "no-cache" in hdrs["cache-control"] and "immutable" not in hdrs["cache-control"], "fallback thumb is not immutable")
            etag1 = hdrs["etag"]
            st304, _, _ = req(port, "GET", f"/art/{art_id}/thumb", headers={**auth_h, "If-None-Match": "W/" + etag1})
            check(st304 == 304, "weak ETag matches for 304")
            st, _, _ = req(port, "POST", f"/art/{art_id}/thumb", PNG2, {**auth_h, "Content-Type": "image/png"})
            check(st == 200, "thumb upload succeeds")
            st, hdrs, _ = req(port, "GET", f"/art/{art_id}/thumb", headers=auth_h)
            check(st == 200 and hdrs["etag"] != etag1 and "immutable" in hdrs["cache-control"], "uploaded thumb updates ETag and becomes immutable")

            # Art validation edge cases
            check(req(port, "POST", f"/art?card={null_faces_id}", PNG, {**auth_h, "Content-Type": "image/png"})[0] == 400, "null card_faces returns 400 not 500")
            st, _, raw = req(port, "POST", f"/art/{art_id}/thumb", PNG + b"x" * (260 * 1024), {**auth_h, "Content-Type": "image/png"})
            check(st == 413 and b"256 KB" in raw, "oversized thumb reports 256 KB limit")
            check(req(port, "POST", "/art/999999/delete", b"{}", {**auth_h, "Content-Type": "application/json"})[0] == 404, "deleting missing art returns 404")

            # Draft share trims unused uploaded images on publish
            tok = json.loads(req(port, "POST", "/shares", {}, auth_h)[2])["id"]
            h1 = json.loads(req(port, "POST", f"/shares/{tok}/images", PNG, {**auth_h, "Content-Type": "image/png"})[2])["hash"]
            unused_img = PNG + b"unused-draft-bytes"
            h2 = json.loads(req(port, "POST", f"/shares/{tok}/images", unused_img, {**auth_h, "Content-Type": "image/png"})[2])["hash"]
            pub_doc = {"app": "proxy-press", "version": 1, "type": "linked-deck", "deck": {"name": "Trimmed", "entries": [{"qty": 1, "faces": [{"custom": "k1"}]}]}, "settings": {}, "images": {"k1": h1}}
            check(req(port, "POST", f"/shares/{tok}", pub_doc, auth_h)[0] == 200, "publish succeeds")
            check(req(port, "GET", f"/share/{tok}/images/{h1}")[0] == 200, "referenced image served")
            check(req(port, "GET", f"/share/{tok}/images/{h2}")[0] == 404, "unused draft image trimmed on publish")

            # Manifest invalidates when nested frame style changes
            body1, etag_m1 = app.asset_manifest_data()
            time.sleep(0.02)
            style_path.write_text("v2-edited")
            body2, etag_m2 = app.asset_manifest_data()
            check(etag_m1 != etag_m2 and b"v2-edited" in body2, "asset manifest detects nested style edit")

            # singleflight + relay concurrent HTTPError stream safety
            sf_calls = [0]
            def mock_urlopen(r, timeout=30):
                sf_calls[0] += 1
                time.sleep(0.15)
                raise urllib.error.HTTPError(r.full_url, 503, "Service Unavailable", {}, io.BytesIO(b"<html>503</html>"))
            orig_urlopen = app.urllib.request.urlopen
            app.urllib.request.urlopen = mock_urlopen
            results = []
            def worker():
                results.append(req(port, "GET", "/mpc/2/sources/", headers=auth_h))
            threads = [threading.Thread(target=worker) for _ in range(4)]
            for th in threads:
                th.start()
            for th in threads:
                th.join(timeout=5)
            app.urllib.request.urlopen = orig_urlopen
            check(sf_calls[0] == 1, "singleflight coalesced 4 concurrent MPC requests into 1 upstream call")
            check(len(results) == 4 and all(s == 503 and json.loads(b).get("name") == "Relay error" for s, _, b in results), "singleflight HTTPError returns valid JSON to all concurrent callers")

            # Redirect handler rejects 302
            try:
                app._NoRedirectHandler().redirect_request(
                    urllib.request.Request("https://api.scryfall.com/cards/named"),
                    io.BytesIO(b""), 302, "Found", {}, "http://169.254.169.254/latest/meta-data"
                )
                check(False, "redirect should raise")
            except urllib.error.HTTPError as e:
                check(e.code == 302, "_NoRedirectHandler rejects redirects")

            # ident_match case-insensitive UUID & cache_mem immutability
            check(app.ident_match({"id": card_id.upper()}, {"id": card_id}), "ident_match handles uppercase UUID")
            app.cache_put("mut:test", {"a": 1})
            d1 = app.cache_get("mut:test", 60)
            d1["a"] = 999
            d2 = app.cache_get("mut:test", 60)
            check(d2["a"] == 1, "cache_mem isolates cached dicts from mutation")
        finally:
            srv.shutdown()
            srv.server_close()
            t.join(timeout=5)

        # 2. BASIC_AUTH rate limiting & TRUST_PROXY rightmost-untrusted XFF parsing
        app2 = load_server({
            "CACHE": str(cache),
            "ASSETS": str(assets),
            "PASSWORD": "",
            "BASIC_AUTH": "admin:pw123",
            "PUBLIC_URL": "",
            "TRUST_PROXY": "private",
        })
        srv2 = app2.Server(("127.0.0.1", 0), app2.Handler)
        t2 = threading.Thread(target=srv2.serve_forever, daemon=True)
        t2.start()
        try:
            p2 = srv2.server_port
            bad_auth = {"Authorization": "Basic " + base64.b64encode(b"admin:wrong").decode(), "X-Forwarded-For": "9.9.9.9, 203.0.113.10, 10.0.0.5", "CF-Connecting-IP": "8.8.8.8"}
            for i in range(8):
                # Even if client spoofs leftmost XFF and CF-Connecting-IP, rightmost untrusted IP (203.0.113.10) is tracked.
                h = {**bad_auth, "X-Forwarded-For": f"198.51.100.{i}, 203.0.113.10, 10.0.0.5", "CF-Connecting-IP": f"192.0.2.{i}"}
                check(req(p2, "GET", "/healthz")[0] == 200, "healthz open")
                check(req(p2, "GET", "/", headers=h)[0] == 401, f"basic auth attempt {i+1} fails with 401")
            check(req(p2, "GET", "/", headers={**bad_auth, "X-Forwarded-For": "198.51.100.99, 203.0.113.10"})[0] == 429, "basic auth rate-limits by rightmost untrusted XFF IP")
        finally:
            srv2.shutdown()
            srv2.server_close()
            t2.join(timeout=5)

    print(f"PASS - {checks} backend audit checks")


if __name__ == "__main__":
    main()
