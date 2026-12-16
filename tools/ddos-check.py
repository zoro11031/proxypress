#!/usr/bin/env python3
"""Regression checks for Layer-7 DDoS, rate limiting, auto-ban, Slowloris, and connection caps."""
import http.client
import json
import os
from pathlib import Path
import shlex
import socket
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parent.parent


def server_cmd(port):
    custom = os.environ.get("PROXYPRESS_SERVER_CMD", "").strip()
    if custom:
        return [*shlex.split(custom), str(port)]
    bin_path = Path(tempfile.gettempdir()) / "proxypress-server-check"
    subprocess.run(["go", "build", "-o", str(bin_path), "./cmd/proxypress-server"], cwd=ROOT, check=True)
    return [str(bin_path), str(port)]


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def start_server(cache, extra_env):
    port = free_port()
    env = {
        **os.environ,
        "CACHE": str(cache),
        "PASSWORD": "",
        "BASIC_AUTH": "",
        "NO_BROWSER": "1",
        **extra_env,
    }
    proc = subprocess.Popen(
        server_cmd(port),
        cwd=ROOT,
        env=env,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    for _ in range(100):
        try:
            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=2)
            conn.request("GET", "/healthz")
            r = conn.getresponse()
            r.read()
            conn.close()
            if r.status == 200:
                return proc, port
        except OSError:
            time.sleep(0.05)
    proc.terminate()
    raise RuntimeError("server did not start")


def req(port, method, path, body=None, headers=None, timeout=5):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    h = dict(headers or {})
    if body is not None and not isinstance(body, bytes):
        body = json.dumps(body).encode()
        h.setdefault("Content-Type", "application/json")
    conn.request(method, path, body, h)
    resp = conn.getresponse()
    raw = resp.read()
    hdrs = {k.lower(): v for k, v in resp.getheaders()}
    conn.close()
    return resp.status, hdrs, raw


def main():
    checks = 0

    def check(ok, label):
        nonlocal checks
        checks += 1
        assert ok, label

    with tempfile.TemporaryDirectory(prefix="pp-ddos-") as cache:
        # 1. Per-IP tiered rate limits, auto-ban, loopback /healthz exemption, URI/header limits, global circuit breaker
        srv, port = start_server(cache, {
            "TRUST_PROXY": "private",
            "RATE_LIMIT_RPM": "6",
            "RATE_LIMIT_API_RPM": "3",
            "RATE_LIMIT_AUTH_RPM": "2",
            "RATE_LIMIT_GLOBAL_RPM": "18",
            "DDOS_BAN_SECONDS": "60",
            "DDOS_BAN_STRIKES": "3",
            "SOCKET_TIMEOUT": "2",
            "BODY_READ_TIMEOUT": "2",
        })
        try:
            # Auth bucket limit (2 burst) for client IP A
            ip_a = {"X-Forwarded-For": "203.0.113.10"}
            for i in range(2):
                st, _, _ = req(port, "POST", "/account/login", {"username": "nobody", "password": "wrongpassword"}, ip_a)
                check(st == 401, f"auth request {i+1} allowed within auth burst")
            st, hdrs, raw = req(port, "POST", "/account/login", {"username": "nobody", "password": "wrongpassword"}, ip_a)
            check(st == 429 and int(hdrs.get("retry-after", "0")) >= 1 and hdrs.get("connection") == "close", "auth burst triggers 429 with Retry-After and Connection: close")
            check(json.loads(raw).get("name") == "Rate limited", "API 429 returns JSON error payload")

            # Auto-ban escalation after 3 strikes (already 1 strike above; 2 more trigger 60s ban)
            req(port, "POST", "/account/login", {"username": "nobody", "password": "wrongpassword"}, ip_a)
            st, hdrs, _ = req(port, "POST", "/account/login", {"username": "nobody", "password": "wrongpassword"}, ip_a)
            check(st == 429 and int(hdrs.get("retry-after", "0")) >= 50, "repeated 429s trigger temporary IP ban")
            # Now even general GET / from ip_a is blocked by ban
            st, hdrs, _ = req(port, "GET", "/", headers=ip_a)
            check(st == 429 and int(hdrs.get("retry-after", "0")) >= 50, "banned IP blocked on all endpoints including GET /")

            # Different IP B is unaffected while A is banned
            ip_b = {"X-Forwarded-For": "203.0.113.20"}
            check(req(port, "GET", "/account/me", headers=ip_b)[0] == 200, "other client IP stays unaffected while attacker IP is banned")

            # API bucket limit (3 burst) for client IP C
            ip_c = {"X-Forwarded-For": "203.0.113.30"}
            for i in range(3):
                st, _, _ = req(port, "GET", "/account/state", headers=ip_c)
                check(st == 401, f"API request {i+1} within API burst")
            st, hdrs, _ = req(port, "GET", "/account/state", headers=ip_c)
            check(st == 429 and int(hdrs.get("retry-after", "0")) >= 1, "API burst triggers 429")

            # Oversized URI (414) and too many headers (431)
            ip_d = {"X-Forwarded-For": "203.0.113.40"}
            st, _, _ = req(port, "GET", "/" + "a" * 4200, headers=ip_d)
            check(st == 414, "oversized URI rejected with 414")
            many_hdrs = {**ip_d, **{f"X-Pad-{i}": "1" for i in range(70)}}
            st, _, _ = req(port, "GET", "/account/me", headers=many_hdrs)
            check(st == 431, "excessive header count rejected with 431")

            # Global circuit breaker trips across distinct IPs
            tripped = False
            for i in range(25):
                st, _, _ = req(port, "GET", "/account/me", headers={"X-Forwarded-For": f"198.51.100.{i+1}"})
                if st == 429:
                    tripped = True
                    break
            check(tripped, "global circuit breaker trips across distributed IPs")

            # Loopback /healthz ALWAYS succeeds even when global limiter is exhausted
            check(req(port, "GET", "/healthz")[0] == 200, "loopback /healthz exempted from rate limit during flood")

            # Slow-POST protection: client advertises body but trickles slowly -> 408 timeout
            s = socket.create_connection(("127.0.0.1", port), timeout=6)
            s.sendall(
                b"POST /account/login HTTP/1.1\r\n"
                b"Host: 127.0.0.1\r\n"
                b"X-Forwarded-For: 203.0.113.99\r\n"
                b"Content-Type: application/json\r\n"
                b"Content-Length: 100\r\n\r\n"
                b"{\"a\":"
            )
            # Server has global burst exhausted, wait or test on fresh server below; close here
            s.close()
        finally:
            srv.terminate()
            srv.wait(timeout=10)

        # 2. Per-IP concurrent socket cap & Slow-POST timeout (direct non-proxy mode)
        srv2, port2 = start_server(cache, {
            "TRUST_PROXY": "",
            "RATE_LIMIT_MAX_CONNS": "2",
            "SOCKET_TIMEOUT": "2",
            "BODY_READ_TIMEOUT": "2",
        })
        held = []
        try:
            # Open 2 idle sockets (fills MAX_CONNS_PER_IP=2)
            for _ in range(2):
                sock = socket.create_connection(("127.0.0.1", port2), timeout=3)
                held.append(sock)
            time.sleep(0.1)
            # 3rd concurrent socket from same IP should be dropped immediately by Server.process_request
            dropped = False
            try:
                st, _, _ = req(port2, "GET", "/healthz", timeout=2)
                dropped = False
            except (http.client.HTTPException, OSError):
                dropped = True
            check(dropped, "3rd concurrent socket from same IP dropped when RATE_LIMIT_MAX_CONNS=2")
            for sock in held:
                sock.close()
            held.clear()
            time.sleep(0.1)
            check(req(port2, "GET", "/healthz")[0] == 200, "connections accepted again after idle sockets close")

            # Slow-POST body timeout -> 408
            s = socket.create_connection(("127.0.0.1", port2), timeout=6)
            s.sendall(
                b"POST /account/login HTTP/1.1\r\n"
                b"Host: 127.0.0.1\r\n"
                b"Content-Type: application/json\r\n"
                b"Content-Length: 100\r\n\r\n"
                b"{\"u\":"
            )
            resp_data = s.recv(4096)
            s.close()
            check(b"408" in resp_data, "Slow-POST aborted with 408 Request Timeout")
        finally:
            for sock in held:
                try:
                    sock.close()
                except OSError:
                    pass
            srv2.terminate()
            srv2.wait(timeout=10)

        # 3. RATE_LIMIT_ENABLED=0 cleanly disables rate limiting
        srv3, port3 = start_server(cache, {
            "RATE_LIMIT_ENABLED": "0",
            "RATE_LIMIT_RPM": "1",
        })
        try:
            statuses = [req(port3, "GET", "/account/me")[0] for _ in range(5)]
            check(all(s == 200 for s in statuses), "RATE_LIMIT_ENABLED=0 disables rate limits")
        finally:
            srv3.terminate()
            srv3.wait(timeout=10)

    print(f"PASS - {checks} DDoS protection checks")


if __name__ == "__main__":
    main()
