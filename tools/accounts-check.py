#!/usr/bin/env python3
"""Regression checks for user accounts, remember-me sessions, state sync, and isolation."""
import base64
import hashlib
import http.client
import json
import os
from pathlib import Path
import shlex
import socket
import sqlite3
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parent.parent
PNG = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII="
)
PNG2 = PNG + b"\x00"


def server_cmd(port):
    custom = os.environ.get("PROXYPRESS_SERVER_CMD", "").strip()
    if custom:
        return [*shlex.split(custom), str(port)]
    bin_path = Path(tempfile.gettempdir()) / "proxypress-server-check"
    subprocess.run(["go", "build", "-o", str(bin_path), "./cmd/proxypress-server"], cwd=ROOT, check=True)
    return [str(bin_path), str(port)]


def main():
    with tempfile.TemporaryDirectory(prefix="pp-accounts-") as cache:
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]

        env = {
            **os.environ,
            "CACHE": cache,
            "PASSWORD": "",
            "BASIC_AUTH": "",
            "NO_BROWSER": "1",
            "ACCOUNT_STORAGE_MB": "1",
        }
        server = subprocess.Popen(
            server_cmd(port),
            cwd=ROOT,
            env=env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        checks = 0

        def check(ok, label):
            nonlocal checks
            checks += 1
            assert ok, label

        def req(method, path, body=None, cookie="", mime="application/json", extra=None):
            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
            headers = dict(extra or {})
            if cookie:
                headers["Cookie"] = cookie
            if body is not None:
                headers.setdefault("Content-Type", mime)
                body = body if isinstance(body, bytes) else json.dumps(body).encode()
            conn.request(method, path, body, headers)
            resp = conn.getresponse()
            raw = resp.read()
            hdrs = {k.lower(): v for k, v in resp.getheaders()}
            conn.close()
            return resp.status, hdrs, raw

        def wait_ready():
            for _ in range(100):
                try:
                    if req("GET", "/healthz")[0] == 200:
                        return
                except OSError:
                    time.sleep(0.05)
            raise RuntimeError("server did not start")

        try:
            wait_ready()

            # 1. Unauthenticated /account/me returns 200 (never 401)
            st, _, raw = req("GET", "/account/me")
            me = json.loads(raw)
            check(st == 200 and me["accountsEnabled"] is True and me["authenticated"] is False, "GET /account/me unauthenticated returns 200")
            check(req("GET", "/account/state")[0] == 401, "GET /account/state requires account session")

            # 2. Validation and CSRF checks
            check(req("POST", "/account/register", {"username": "a", "password": "password123"})[0] == 400, "rejects 1-char username")
            check(req("POST", "/account/register", {"username": "bad user!", "password": "password123"})[0] == 400, "rejects invalid username chars")
            check(req("POST", "/account/register", {"username": "alice", "password": "short"})[0] == 400, "rejects short password")
            check(req("POST", "/account/register", {"username": "alice", "password": "password123"}, extra={"Origin": "https://evil.example"})[0] == 403, "cross-origin register rejected")

            # 3. Register with remember=False -> session cookie (no Max-Age)
            st, hdrs, raw = req("POST", "/account/register", {"username": "Alice", "password": "password123", "remember": False})
            data = json.loads(raw)
            sc = hdrs.get("set-cookie", "")
            check(st == 201 and data["authenticated"] and data["user"]["username"] == "Alice" and data["remember"] is False, "register succeeds with remember=False")
            check("pp_account=" in sc and "HttpOnly" in sc and "Max-Age=" not in sc, "remember=False sets session cookie without Max-Age")
            alice_session_cookie = sc.split(";")[0]

            # Duplicate username (case-insensitive)
            check(req("POST", "/account/register", {"username": "alice", "password": "password123"})[0] == 409, "duplicate username case-insensitive rejected")

            # 4. Login with remember=True -> persistent cookie (Max-Age=2592000)
            st, hdrs, raw = req("POST", "/account/login", {"username": "alice", "password": "password123", "remember": True})
            data = json.loads(raw)
            sc = hdrs.get("set-cookie", "")
            check(st == 200 and data["authenticated"] and data["user"]["username"] == "Alice" and data["remember"] is True, "case-insensitive login with remember=True")
            check("Max-Age=2592000" in sc and "HttpOnly" in sc, "remember=True sets 30-day Max-Age cookie")
            alice_remember_cookie = sc.split(";")[0]

            # 5. Wrong password returns 401
            check(req("POST", "/account/login", {"username": "Alice", "password": "wrongpassword"})[0] == 401, "wrong password rejected")

            # 6. Upload custom artwork & check deduplication
            st, _, raw = req("POST", "/account/images", PNG, cookie=alice_remember_cookie, mime="image/png")
            h1 = json.loads(raw)["hash"]
            check(st == 200 and h1 == hashlib.sha256(PNG).hexdigest(), "account image upload returns sha256")
            st, _, raw = req("POST", "/account/images/check", {"hashes": [h1, "f" * 64]}, cookie=alice_remember_cookie)
            chk = json.loads(raw)
            check(st == 200 and chk["present"] == [h1] and chk["missing"] == ["f" * 64], "image check reports present and missing")
            st, hdrs, body = req("GET", f"/account/images/{h1}", cookie=alice_remember_cookie)
            check(st == 200 and body == PNG and "immutable" in hdrs.get("cache-control", ""), "account image served to owner")

            # 7. Save decks + printing/alignment settings state
            state_v1 = {
                "version": 1,
                "decks": [{"id": "d1", "name": "Legacy Cube", "entries": [{"uid": "e1", "name": "Sol Ring", "qty": 1, "faces": [{"name": "Sol Ring", "custom": "img-1"}]}]}],
                "settings": {"pageSize": "a4", "offsetX": 0.75, "offsetY": -0.5, "backOffsetX": 1.25, "backOffsetY": -0.8, "backScaleX": 100.2, "backRotate": 0.15},
                "calibrationProfiles": [{"id": "cp1", "name": "Canon Laser A4", "printer": "laser", "settings": {"offsetX": 0.75, "backOffsetX": 1.25}}],
                "presets": [{"id": "p1", "name": "My Preset", "settings": {"pageSize": "a4"}}],
                "images": {"img-1": h1},
            }
            st, _, raw = req("POST", "/account/state", {"state": state_v1, "baseRevision": 0}, cookie=alice_remember_cookie)
            saved = json.loads(raw)
            check(st == 200 and saved["revision"] == 1 and saved["deckCount"] == 1, "save account state revision 1")

            # Unreferenced image hash in state rejected
            bad_state = {**state_v1, "images": {"img-1": "e" * 64}}
            check(req("POST", "/account/state", {"state": bad_state, "baseRevision": 1}, cookie=alice_remember_cookie)[0] == 400, "unuploaded image hash in state rejected")

            # Stale baseRevision triggers 409 conflict
            check(req("POST", "/account/state", {"state": state_v1, "baseRevision": 0}, cookie=alice_remember_cookie)[0] == 409, "stale baseRevision returns 409 conflict")
            # Force save resolves conflict
            st, _, raw = req("POST", "/account/state", {"state": state_v1, "baseRevision": 0, "force": True}, cookie=alice_remember_cookie)
            check(st == 200 and json.loads(raw)["revision"] == 2, "force=True resolves conflict")

            # 8. Second user isolation, cross-user check oracle blocked, & quota enforcement
            st, hdrs, _ = req("POST", "/account/register", {"username": "bob", "password": "bobpassword1", "remember": False})
            check(st == 201, "register second user bob")
            bob_cookie = hdrs["set-cookie"].split(";")[0]
            check(req("GET", f"/account/images/{h1}", cookie=bob_cookie)[0] == 404, "bob cannot read alice's unlinked image")
            st, _, raw = req("POST", "/account/images/check", {"hashes": [h1]}, cookie=bob_cookie)
            bob_chk = json.loads(raw)
            check(st == 200 and bob_chk["present"] == [] and bob_chk["missing"] == [h1], "images/check does not leak or link another user's hash")
            check(req("GET", f"/account/images/{h1}", cookie=bob_cookie)[0] == 404, "bob still cannot read alice's image after probing hash")
            st, _, raw = req("GET", "/account/state", cookie=bob_cookie)
            check(st == 200 and json.loads(raw)["state"] is None, "bob sees empty state isolated from alice")

            # Oversized password rejected immediately
            check(req("POST", "/account/login", {"username": "Alice", "password": "x" * 500})[0] == 401, "oversized login password rejected")
            check(req("POST", "/account/password", {"currentPassword": "x" * 500, "newPassword": "newpassword123"}, cookie=alice_remember_cookie)[0] == 401, "oversized currentPassword rejected")

            # Switching users while sending old cookie revokes old session
            st, hdrs, _ = req("POST", "/account/login", {"username": "bob", "password": "bobpassword1", "remember": False}, cookie=alice_session_cookie)
            check(st == 200, "re-login with previous session cookie succeeds")
            check(json.loads(req("GET", "/account/me", cookie=alice_session_cookie)[2])["authenticated"] is False, "previous session cookie revoked on re-login")
            bob_cookie = hdrs["set-cookie"].split(";")[0]

            # Re-create second alice session to test password change revoking other sessions
            st, hdrs, _ = req("POST", "/account/login", {"username": "Alice", "password": "password123", "remember": False})
            check(st == 200, "create second alice session")
            alice_session_cookie = hdrs["set-cookie"].split(";")[0]

            # Quota test for bob (1 MB limit)
            big1 = PNG + b"a" * (600 * 1024)
            big2 = PNG + b"b" * (600 * 1024)
            check(req("POST", "/account/images", big1, cookie=bob_cookie, mime="image/png")[0] == 200, "first 600KB upload fits 1MB quota")
            check(req("POST", "/account/images", big2, cookie=bob_cookie, mime="image/png")[0] == 507, "second 600KB upload exceeds 1MB quota")

            # 9. Restart server -> remembered session & state & images survive
            server.terminate()
            server.wait(timeout=10)
            server = subprocess.Popen(
                server_cmd(port),
                cwd=ROOT,
                env=env,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            wait_ready()

            st, _, raw = req("GET", "/account/me", cookie=alice_remember_cookie)
            me = json.loads(raw)
            check(st == 200 and me["authenticated"] and me["hasData"] and me["deckCount"] == 1 and me["revision"] == 2, "remembered session survives server restart")
            st, _, raw = req("GET", "/account/state", cookie=alice_remember_cookie)
            got = json.loads(raw)["state"]
            check(st == 200 and got["decks"][0]["name"] == "Legacy Cube" and got["settings"]["backOffsetX"] == 1.25 and got["calibrationProfiles"][0]["name"] == "Canon Laser A4", "decks and alignment settings survive restart")
            check(req("GET", f"/account/images/{h1}", cookie=alice_remember_cookie)[0] == 200, "account artwork survives restart")

            # 10. Password change revokes other sessions while keeping current session valid
            check(req("POST", "/account/password", {"currentPassword": "wrong", "newPassword": "newpassword123"}, cookie=alice_remember_cookie)[0] == 401, "password change rejects wrong current password")
            check(req("POST", "/account/password", {"currentPassword": "password123", "newPassword": "newpassword123"}, cookie=alice_remember_cookie)[0] == 200, "password change succeeds")
            check(json.loads(req("GET", "/account/me", cookie=alice_remember_cookie)[2])["authenticated"] is True, "current session stays active after password change")
            check(json.loads(req("GET", "/account/me", cookie=alice_session_cookie)[2])["authenticated"] is False, "other sessions revoked after password change")

            # 11. Logout revokes session server-side
            st, hdrs, _ = req("POST", "/account/logout", {}, cookie=alice_remember_cookie)
            check(st == 200 and "Max-Age=0" in hdrs.get("set-cookie", ""), "logout clears account cookie")
            check(json.loads(req("GET", "/account/me", cookie=alice_remember_cookie)[2])["authenticated"] is False, "logged out token rejected server-side")

            # 12. Share token cannot access account API
            st, _, raw = req("POST", "/shares", {})
            tok = json.loads(raw)["id"]
            h_share = json.loads(req("POST", f"/shares/{tok}/images", PNG, mime="image/png")[2])["hash"]
            pub = {"app": "proxy-press", "version": 1, "type": "linked-deck", "deck": {"name": "S", "entries": [{"qty": 1, "faces": [{"custom": "a"}]}]}, "settings": {}, "images": {"a": h_share}}
            check(req("POST", f"/shares/{tok}", pub)[0] == 200, "publish share")
            check(req("GET", f"/share/{tok}/account/me")[0] == 404, "share token cannot reach /account/me")

            # 13. Verify DB schema integrity & file permissions (0o600)
            db_file = Path(cache) / "accounts.sqlite3"
            check((db_file.stat().st_mode & 0o777) == 0o600, "accounts.sqlite3 permissions are 0600")
            with sqlite3.connect(db_file) as db:
                user_count = db.execute("SELECT COUNT(*) FROM users").fetchone()[0]
                check(user_count == 2, "two users persisted in accounts.sqlite3")

            # 13b. Registration rate limit (10 registrations/hour per IP since restart)
            for idx in range(10):
                st, _, _ = req("POST", "/account/register", {"username": f"rateuser{idx}", "password": "password123"})
                check(st == 201, f"registration {idx + 1} within limit succeeds")
            check(req("POST", "/account/register", {"username": "rateuser_over", "password": "password123"})[0] == 429, "11th registration from same IP rate-limited with 429")
        finally:
            server.terminate()
            server.wait(timeout=10)

        # 14. Verify server PASSWORD gate /login remember-me toggle + /account protection
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        env_pw = {**env, "PASSWORD": "site-secret"}
        server = subprocess.Popen(
            server_cmd(port),
            cwd=ROOT,
            env=env_pw,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        try:
            wait_ready()
            check(req("GET", "/account/me")[0] == 401, "PASSWORD gate blocks /account/me when signed out of site")
            st, hdrs, _ = req("GET", "/")
            check(st == 200 and hdrs.get("referrer-policy") == "same-origin", "login page sends Referrer-Policy: same-origin")
            check(req("POST", "/login", b"password=site-secret", mime="application/x-www-form-urlencoded", extra={"Origin": "https://evil.example"})[0] == 403, "cross-origin /login rejected")
            check(req("POST", "/login", b"password=site-secret", mime="application/x-www-form-urlencoded", extra={"Origin": "null"})[0] == 403, "null-origin /login without Sec-Fetch-Site rejected")
            check(req("POST", "/login", b"password=site-secret", mime="application/x-www-form-urlencoded", extra={"Origin": "null", "Sec-Fetch-Site": "cross-site"})[0] == 403, "null-origin cross-site /login rejected")
            check(req("POST", "/login", b"password=site-secret", mime="application/x-www-form-urlencoded", extra={"Origin": "null", "Sec-Fetch-Site": "same-origin"})[0] == 303, "null-origin same-origin /login accepted")
            # Remember unchecked on form -> session cookie
            st, hdrs, _ = req("POST", "/login", b"password=site-secret&remember_present=1", mime="application/x-www-form-urlencoded")
            check(st == 303 and "Max-Age=" not in hdrs.get("set-cookie", ""), "/login without remember sets session cookie")
            # Remember checked on form -> persistent cookie
            st, hdrs, _ = req("POST", "/login", b"password=site-secret&remember_present=1&remember=1", mime="application/x-www-form-urlencoded")
            check(st == 303 and "Max-Age=" in hdrs.get("set-cookie", ""), "/login with remember=1 sets persistent cookie")
            site_cookie = hdrs["set-cookie"].split(";")[0]
            st, _, raw = req("GET", "/account/me", cookie=site_cookie)
            check(st == 200 and json.loads(raw)["accountsEnabled"] is True, "/account/me works after site PASSWORD gate")
        finally:
            server.terminate()
            server.wait(timeout=10)

    print(f"PASS - {checks} account checks")


if __name__ == "__main__":
    main()
