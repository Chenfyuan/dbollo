"""Runs a real Dbollo server binary for integration tests and drives it
through its management API.

The binary comes from the DBOLLO_SERVER_BINARY environment variable; tests
are skipped when it is missing unless DBOLLO_IT_REQUIRED=1.
"""

from __future__ import annotations

import http.cookiejar
import json
import os
import socket
import subprocess
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any, Dict, Optional
from urllib.parse import quote

import pytest


def binary() -> str:
    p = os.environ.get("DBOLLO_SERVER_BINARY", "")
    if not p or not os.access(p, os.X_OK):
        msg = ("dbollo server binary not found; build it with `cd server && go build -o ../bin/dbollo ./cmd/dbollo` "
               "and set DBOLLO_SERVER_BINARY=<path>")
        if os.environ.get("DBOLLO_IT_REQUIRED") in ("1", "true"):
            pytest.fail(msg)
        pytest.skip(msg)
    return os.path.abspath(p)


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def _seg(s: str) -> str:
    return quote(s, safe="")


class DbolloTestServer:
    def __init__(self, data_dir: Path) -> None:
        self.binary = binary()
        self.data_dir = data_dir
        self.port = _free_port()
        self.proc: Optional[subprocess.Popen] = None
        self._opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
                                                   urllib.request.ProxyHandler({}))
        self.start()

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.port}"

    def start(self) -> None:
        self.data_dir.mkdir(parents=True, exist_ok=True)
        log = open(self.data_dir / "server.log", "ab")
        env = dict(os.environ, DBOLLO_ADMIN_PASSWORD="admin123")
        self.proc = subprocess.Popen([self.binary, "-addr", f"127.0.0.1:{self.port}", "-data", str(self.data_dir)],
                                     stdout=log, stderr=subprocess.STDOUT, env=env)
        log.close()
        deadline = time.monotonic() + 15
        while True:
            try:
                with self._opener.open(self.url + "/healthz", timeout=2) as r:
                    if r.status == 200:
                        break
            except OSError:
                pass
            if self.proc.poll() is not None:
                raise RuntimeError("dbollo server exited: " + (self.data_dir / "server.log").read_text())
            if time.monotonic() > deadline:
                raise RuntimeError("dbollo server did not start")
            time.sleep(0.05)
        self.call("POST", "/api/login", {"username": "admin", "password": "admin123"})

    def stop(self) -> None:
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(5)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()

    def restart(self) -> None:
        self.stop()
        self.start()

    def call(self, method: str, path: str, body: Any = None) -> Any:
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.url + path, data=data, method=method,
                                     headers={"Content-Type": "application/json"})
        try:
            with self._opener.open(req, timeout=10) as r:
                text = r.read().decode()
        except urllib.error.HTTPError as e:
            raise RuntimeError(f"{method} {path} -> HTTP {e.code}: {e.read().decode()}") from None
        return json.loads(text) if text.strip() else None

    def _ns(self, app: str, env: str, ns: str) -> str:
        return f"/api/apps/{_seg(app)}/envs/{_seg(env)}/clusters/default/namespaces/{_seg(ns)}"

    def create_app(self, app: str, client_auth: Optional[str] = None) -> None:
        """client_auth: off, warn or enforce; None keeps the server's default (enforce)."""
        body: Dict[str, Any] = {"id": app, "name": app}
        if client_auth:
            body["clientAuthMode"] = client_auth
        self.call("POST", "/api/apps", body)

    def set_client_auth(self, app: str, mode: str) -> None:
        self.call("PUT", f"/api/apps/{_seg(app)}", {"name": app, "clientAuthMode": mode})

    def create_namespace(self, app: str, ns: str, fmt: str) -> None:
        self.call("POST", f"/api/apps/{_seg(app)}/namespaces", {"name": ns, "format": fmt})

    def set_item(self, app: str, env: str, ns: str, key: str, value: str, secret: bool = False) -> None:
        body = {"value": value, "secret": True} if secret else {"value": value}
        self.call("PUT", self._ns(app, env, ns) + "/items/" + _seg(key), body)

    def set_text(self, app: str, env: str, ns: str, text: str) -> None:
        self.call("PUT", self._ns(app, env, ns) + "/text", {"text": text})

    def publish(self, app: str, env: str, ns: str) -> int:
        return _release_id(self.call("POST", self._ns(app, env, ns) + "/publish", {"title": "test"}))

    def publish_gray_to_labels(self, app: str, env: str, ns: str, *labels: str) -> int:
        gray = {"labels": list(labels), "ips": [], "percent": 0}
        return _release_id(self.call("POST", self._ns(app, env, ns) + "/publish", {"title": "gray", "gray": gray}))

    def promote_gray(self, app: str, env: str, ns: str) -> int:
        return _release_id(self.call("POST", self._ns(app, env, ns) + "/gray/promote"))

    def create_client_token(self, app: str) -> str:
        t = self.call("POST", f"/api/apps/{_seg(app)}/tokens", {"name": f"it-{time.time_ns()}", "scope": "client"})
        return t["token"]


def _release_id(res: Any) -> int:
    if isinstance(res, dict):
        rel = res.get("release")
        if isinstance(rel, dict) and isinstance(rel.get("id"), int):
            return rel["id"]
        if isinstance(res.get("id"), int):
            return res["id"]
    raise RuntimeError(f"no release in {res}")
