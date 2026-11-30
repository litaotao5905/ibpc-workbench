#!/usr/bin/env python3
"""Public read-only L1 checks for the authorized :18081 test host.

Refuses :18080. Does not follow login into Feishu. Writes a redacted JSON
report: no app_id, cookies, tokens, or raw auth-options body.
"""
import json
import os
import socket
import time
import urllib.error
import urllib.request

OUT = os.environ.get("L1_OUT", "/opt/cursor/artifacts/round3/l1-redacted.json")
BASE = os.environ.get("L1_BASE", "http://224g1j6892.zicp.fun:18081").rstrip("/")
EXPECTED_REDIRECT = "http://224g1j6892.zicp.fun:18081/api/feishu/oauth/callback"
TIMEOUT = 20


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def refuse_forbidden(url):
    if ":18080" in url or url.rstrip("/").endswith(":18080"):
        raise SystemExit("refusing :18080")
    host = urllib.request.urlparse(url).hostname or ""
    if host.startswith("192.168.") or host in {"10.0.0.1", "localhost"} and ":18080" in url:
        raise SystemExit("refusing non-authorized host")


def call(method, path, body=None, headers=None):
    url = BASE + path
    refuse_forbidden(url)
    req = urllib.request.Request(url, data=body, method=method, headers=headers or {})
    opener = urllib.request.build_opener(NoRedirect)
    started = time.perf_counter()
    try:
        with opener.open(req, timeout=TIMEOUT) as resp:
            raw = resp.read(200000)
            elapsed = time.perf_counter() - started
            return {
                "ok": True,
                "status": resp.status,
                "elapsed_s": round(elapsed, 3),
                "headers": {k.lower(): v for k, v in resp.headers.items()},
                "body": raw,
            }
    except urllib.error.HTTPError as err:
        raw = err.read(200000)
        elapsed = time.perf_counter() - started
        return {
            "ok": True,
            "status": err.code,
            "elapsed_s": round(elapsed, 3),
            "headers": {k.lower(): v for k, v in err.headers.items()},
            "body": raw,
            "http_error": True,
        }
    except Exception as err:
        elapsed = time.perf_counter() - started
        return {
            "ok": False,
            "status": None,
            "elapsed_s": round(elapsed, 3),
            "error_type": type(err).__name__,
            "error": str(err),
            "body": b"",
            "headers": {},
        }


def json_body(result):
    try:
        return json.loads(result.get("body") or b"")
    except Exception:
        return None


def cookie_names(result):
    raw = result.get("headers", {}).get("set-cookie", "")
    names = []
    for part in raw.split(","):
        piece = part.split(";", 1)[0].strip()
        if "=" in piece:
            names.append(piece.split("=", 1)[0].strip())
    return names


def main():
    refuse_forbidden(BASE)
    report = {"base": BASE, "cases": []}

    health = call("GET", "/api/health")
    health_json = json_body(health) if health["ok"] else None
    allowed = {}
    if isinstance(health_json, dict):
        for key in ("status", "app", "version", "mock"):
            if key in health_json:
                allowed[key] = health_json[key]
    report["cases"].append({
        "id": "L1-SMOKE-01",
        "path": "/api/health",
        "transport_ok": health["ok"],
        "status": health.get("status"),
        "elapsed_s": health.get("elapsed_s"),
        "error_type": health.get("error_type"),
        "error": health.get("error"),
        "public_fields": allowed,
        "unexpected_keys": sorted(k for k in (health_json or {}) if k not in {"status", "app", "version", "mock"}) if isinstance(health_json, dict) else [],
    })

    options = call("GET", "/api/auth/options")
    options_json = json_body(options) if options["ok"] else None
    data = options_json.get("data") if isinstance(options_json, dict) else None
    redirect = data.get("oauth_redirect_uri") if isinstance(data, dict) else None
    report["cases"].append({
        "id": "L1-SMOKE-03",
        "path": "/api/auth/options",
        "transport_ok": options["ok"],
        "status": options.get("status"),
        "elapsed_s": options.get("elapsed_s"),
        "error_type": options.get("error_type"),
        "error": options.get("error"),
        "code": options_json.get("code") if isinstance(options_json, dict) else None,
        "mock": data.get("mock") if isinstance(data, dict) else None,
        "login_url": data.get("login_url") if isinstance(data, dict) else None,
        "redirect_matches_guide": redirect == EXPECTED_REDIRECT,
        "data_keys": sorted(data.keys()) if isinstance(data, dict) else [],
    })

    login = call("GET", "/login")
    login_text = (login.get("body") or b"").decode("utf-8", "replace")
    report["cases"].append({
        "id": "L1-SMOKE-04-login",
        "path": "/login",
        "transport_ok": login["ok"],
        "status": login.get("status"),
        "elapsed_s": login.get("elapsed_s"),
        "error_type": login.get("error_type"),
        "error": login.get("error"),
        "has_callback_hint": "重定向 URL" in login_text,
        "body_bytes": len(login.get("body") or b""),
    })

    for path, case_id in (("/brand-yumchina.png", "L1-SMOKE-04-brand"), ("/manifest.webmanifest", "L1-SMOKE-04-manifest")):
        got = call("GET", path)
        manifest_name = None
        if path.endswith("webmanifest") and got["ok"]:
            parsed = json_body(got)
            if isinstance(parsed, dict):
                manifest_name = parsed.get("name")
        report["cases"].append({
            "id": case_id,
            "path": path,
            "transport_ok": got["ok"],
            "status": got.get("status"),
            "elapsed_s": got.get("elapsed_s"),
            "error_type": got.get("error_type"),
            "error": got.get("error"),
            "content_type": got.get("headers", {}).get("content-type"),
            "body_bytes": len(got.get("body") or b""),
            "manifest_name": manifest_name,
        })

    anon = []
    for path in ("/api/projects", "/api/conversations", "/api/config", "/api/lists", "/api/auth/me"):
        got = call("GET", path)
        body = json_body(got) if got["ok"] else None
        anon.append({
            "path": path,
            "transport_ok": got["ok"],
            "status": got.get("status"),
            "elapsed_s": got.get("elapsed_s"),
            "error_type": got.get("error_type"),
            "error": got.get("error"),
            "code": body.get("code") if isinstance(body, dict) else None,
            "need_login": body.get("need_login") if isinstance(body, dict) else None,
            "set_cookie_names": cookie_names(got),
        })
    report["cases"].append({"id": "L1-SMOKE-05", "checks": anon})

    mock = call("POST", "/api/auth/mock-login", body=b"{}", headers={"Content-Type": "application/json"})
    mock_json = json_body(mock) if mock["ok"] else None
    names = cookie_names(mock)
    report["cases"].append({
        "id": "L1-SMOKE-06",
        "path": "/api/auth/mock-login",
        "transport_ok": mock["ok"],
        "status": mock.get("status"),
        "elapsed_s": mock.get("elapsed_s"),
        "error_type": mock.get("error_type"),
        "error": mock.get("error"),
        "code": mock_json.get("code") if isinstance(mock_json, dict) else None,
        "msg_is_loopback_refusal": isinstance(mock_json, dict) and "环回" in str(mock_json.get("msg") or ""),
        "set_cookie_names": names,
        "session_cookie_set": "ibpc_session" in names,
    })

    root = call("GET", "/")
    appjs = call("GET", "/app.js")
    report["cases"].append({
        "id": "L1-SMOKE-07",
        "root_status": root.get("status"),
        "root_location": root.get("headers", {}).get("location"),
        "root_elapsed_s": root.get("elapsed_s"),
        "root_error_type": root.get("error_type"),
        "root_error": root.get("error"),
        "appjs_status": appjs.get("status"),
        "appjs_elapsed_s": appjs.get("elapsed_s"),
        "appjs_error_type": appjs.get("error_type"),
        "appjs_error": appjs.get("error"),
    })

    me = call("GET", "/api/auth/me")
    me_json = json_body(me) if me["ok"] else None
    report["cases"].append({
        "id": "L1-SMOKE-06-followup-me",
        "status": me.get("status"),
        "code": me_json.get("code") if isinstance(me_json, dict) else None,
        "need_login": me_json.get("need_login") if isinstance(me_json, dict) else None,
        "elapsed_s": me.get("elapsed_s"),
        "error_type": me.get("error_type"),
        "error": me.get("error"),
    })

    os.makedirs(os.path.dirname(OUT), exist_ok=True)
    with open(OUT, "w", encoding="utf-8") as fh:
        json.dump(report, fh, ensure_ascii=False, indent=2)
    print("wrote", OUT)


if __name__ == "__main__":
    main()
