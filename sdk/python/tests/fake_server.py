"""A tiny in-process stand-in for the Dbollo client API, for unit tests."""

from __future__ import annotations

import json
import socket
import threading
from dataclasses import dataclass
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Dict, List, Optional, Tuple
from urllib.parse import parse_qs, unquote, urlsplit


@dataclass
class Release:
    id: int
    version: int
    format: str
    cfg: Dict[str, str]


@dataclass
class Seen:
    path: str
    query: str
    authorization: Optional[str]
    if_none_match: Optional[str]
    user_agent: Optional[str]


class FakeDbollo:
    def __init__(self) -> None:
        self.releases: Dict[str, Release] = {}
        self.requests: List[Seen] = []
        self.not_modified = 0
        self.watch_calls = 0
        self.poll_calls = 0
        self.sse_enabled = True
        self.forced_status = 0
        self.forced_body = ""
        #: config fetches still to answer with the previous release, like a
        #: replica that has not heard of the new one yet
        self.behind = 0
        self._previous: Dict[str, Release] = {}
        self._ids = 100
        self._lock = threading.Condition()
        self._streams: List[Tuple[BaseHTTPRequestHandler, threading.Event]] = []
        fake = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.0"

            def log_message(self, *args: object) -> None:  # quiet
                pass

            def do_GET(self) -> None:  # noqa: N802
                fake._handle(self)

        self._srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._srv.daemon_threads = True
        self._thread = threading.Thread(target=self._srv.serve_forever, daemon=True)
        self._thread.start()

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self._srv.server_address[1]}"

    # ------------------------------------------------------------- control

    def publish(self, ns: str, cfg: Dict[str, str], fmt: str = "properties") -> int:
        with self._lock:
            old = self.releases.get(ns)
            if old is not None:
                self._previous[ns] = old
            self._ids += 1
            r = Release(self._ids, old.version + 1 if old else 1, fmt, dict(cfg))
            self.releases[ns] = r
            evt = f"event: change\ndata: {json.dumps([self._note(ns, r)])}\n\n".encode()
            for h, done in list(self._streams):
                try:
                    h.wfile.write(evt)
                    h.wfile.flush()
                except OSError:
                    self._streams.remove((h, done))
                    done.set()
            self._lock.notify_all()
            return r.id

    def drop_streams(self) -> None:
        with self._lock:
            streams, self._streams = self._streams, []
        for h, done in streams:
            try:
                h.connection.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            done.set()

    @property
    def open_streams(self) -> int:
        with self._lock:
            return len(self._streams)

    def close(self) -> None:
        self.drop_streams()
        self._srv.shutdown()
        self._srv.server_close()

    # ------------------------------------------------------------ internals

    @staticmethod
    def _note(ns: str, r: Release) -> Dict[str, object]:
        return {"namespace": ns, "releaseId": r.id, "version": r.version, "gray": False}

    def _send(self, h: BaseHTTPRequestHandler, status: int, body: str, headers: Optional[Dict[str, str]] = None) -> None:
        b = body.encode()
        h.send_response(status)
        h.send_header("Content-Type", "application/json; charset=utf-8")
        for k, v in (headers or {}).items():
            h.send_header(k, v)
        if status != 304:
            h.send_header("Content-Length", str(len(b)))
        h.end_headers()
        if status != 304:
            h.wfile.write(b)

    def _known(self, query: str) -> Dict[str, int]:
        out: Dict[str, int] = {}
        for part in (parse_qs(query).get("ns") or [""])[0].split(","):
            if part:
                n, _, i = part.rpartition(":")
                out[n] = int(i)
        return out

    def _changed(self, known: Dict[str, int]) -> List[Dict[str, object]]:
        out = []
        for ns, rid in known.items():
            r = self.releases.get(ns)
            if r is not None and r.id != rid:
                out.append(self._note(ns, r))
        return out

    def _handle(self, h: BaseHTTPRequestHandler) -> None:
        u = urlsplit(h.path)
        with self._lock:
            self.requests.append(Seen(u.path, u.query, h.headers.get("Authorization"),
                                      h.headers.get("If-None-Match"), h.headers.get("User-Agent")))
        if u.path.startswith("/v1/configs/"):
            self._configs(h, u.path)
        elif u.path == "/v1/watch":
            self._watch(h, u.query)
        elif u.path == "/v1/notifications":
            self._notifications(h, u.query)
        else:
            self._send(h, 404, "404 page not found")

    def _forced(self, h: BaseHTTPRequestHandler) -> bool:
        if self.forced_status:
            self._send(h, self.forced_status, self.forced_body)
            return True
        return False

    def _configs(self, h: BaseHTTPRequestHandler, path: str) -> None:
        if self._forced(h):
            return
        ns = unquote(path.rsplit("/", 1)[1])
        r = self.releases.get(ns)
        if r is None:
            self._send(h, 404, '{"error":"namespace not found"}')
            return
        with self._lock:
            if self.behind > 0 and ns in self._previous:
                self.behind -= 1
                r = self._previous[ns]
        etag = f'"{r.id}"'
        if h.headers.get("If-None-Match") == etag:
            with self._lock:
                self.not_modified += 1
            self._send(h, 304, "", {"ETag": etag})
            return
        body = {"namespace": ns, "format": r.format, "releaseId": r.id, "version": r.version,
                "gray": False, "configurations": r.cfg}
        self._send(h, 200, json.dumps(body, ensure_ascii=False), {"ETag": etag})

    def _watch(self, h: BaseHTTPRequestHandler, query: str) -> None:
        with self._lock:
            self.watch_calls += 1
        if self._forced(h):
            return
        if not self.sse_enabled:
            self._send(h, 404, "404 page not found")
            return
        done = threading.Event()
        with self._lock:
            h.send_response(200)
            h.send_header("Content-Type", "text/event-stream")
            h.end_headers()
            first = "retry: 3000\n\n"
            ch = self._changed(self._known(query))
            if ch:
                first += f"event: change\ndata: {json.dumps(ch)}\n\n"
            h.wfile.write(first.encode())
            h.wfile.flush()
            self._streams.append((h, done))
        done.wait()

    def _notifications(self, h: BaseHTTPRequestHandler, query: str) -> None:
        with self._lock:
            self.poll_calls += 1
        if self._forced(h):
            return
        known = self._known(query)
        with self._lock:
            ok = self._lock.wait_for(lambda: bool(self._changed(known)), timeout=1.5)
            ch = self._changed(known) if ok else []
        if ch:
            self._send(h, 200, json.dumps(ch))
        else:
            self._send(h, 304, "")
