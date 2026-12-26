"""Thread-based client for the Dbollo configuration center."""

from __future__ import annotations

import http.client
import json
import logging
import queue
import random
import socket
import ssl
import threading
import time
from concurrent.futures import Executor
from typing import Any, Callable, Dict, List, Mapping, Optional, Tuple
from urllib.parse import quote, urlencode, urlsplit

from . import __version__
from ._cache import LocalCache
from ._flatten import flatten, parse_document
from ._types import (
    ChangeType,
    ConfigChange,
    ConfigChangeEvent,
    ConfigSnapshot,
    DbolloError,
    DbolloOptions,
    HttpStatusError,
    Transport,
)

log = logging.getLogger("dbollo")

#: Set by the server when the app's client auth is in warn mode and the
#: request had no valid token: it was served, but will be refused once the
#: app enforces client auth.
AUTH_WARNING_HEADER = "X-Dbollo-Auth-Warning"

ChangeListener = Callable[[ConfigChangeEvent], Any]

_MIN_BACKOFF = 1.0
_BROKEN_STREAMS_BEFORE_FALLBACK = 3
_NO_DATA = "event stream closed before any data arrived"


class _SseUnusable(OSError):
    """The event stream cannot be used at all, so long polling should take over."""


class _HeaderTimeout(OSError):
    """No response headers within the request timeout."""


class _Http:
    """Minimal HTTP/1.1 GET client on top of http.client (no third-party deps)."""

    def __init__(self, opt: DbolloOptions) -> None:
        u = urlsplit(opt.server)
        self.https = u.scheme == "https"
        self.host = u.hostname or ""
        self.port = u.port
        self.base = u.path.rstrip("/")
        self.ssl = opt.ssl_context
        self.connect_timeout = opt.connect_timeout
        self.headers = {"User-Agent": f"dbollo-python/{__version__}", "Accept-Encoding": "identity"}
        if opt.token:
            self.headers["Authorization"] = "Bearer " + opt.token
        # called with the server's X-Dbollo-Auth-Warning header, if any
        self.on_auth_warning: Optional[Callable[[str], None]] = None

    def open(self, path: str, read_timeout: float, extra: Optional[Mapping[str, str]] = None,
             on_socket: Optional[Callable[[socket.socket], bool]] = None,
             ) -> Tuple[http.client.HTTPConnection, socket.socket, http.client.HTTPResponse]:
        """Sends a GET and waits for the response headers. ``on_socket`` sees the
        socket right after connecting (so another thread can abort the wait);
        returning False cancels the request."""
        if self.https:
            ctx = self.ssl or ssl.create_default_context()
            conn: http.client.HTTPConnection = http.client.HTTPSConnection(
                self.host, self.port, timeout=self.connect_timeout, context=ctx)
        else:
            conn = http.client.HTTPConnection(self.host, self.port, timeout=self.connect_timeout)
        try:
            conn.connect()
            sock = conn.sock
            sock.settimeout(read_timeout)
            if on_socket is not None and not on_socket(sock):
                raise OSError("cancelled")
            h = dict(self.headers)
            if extra:
                h.update(extra)
            conn.request("GET", self.base + path, headers=h)
            try:
                resp = conn.getresponse()
            except socket.timeout as e:
                raise _HeaderTimeout(f"no response within {read_timeout:g}s") from e
            warning = resp.getheader(AUTH_WARNING_HEADER)
            if warning and self.on_auth_warning is not None:
                self.on_auth_warning(warning)
            return conn, sock, resp
        except BaseException:
            conn.close()
            raise

    def get(self, path: str, timeout: float, extra: Optional[Mapping[str, str]] = None
            ) -> Tuple[int, http.client.HTTPMessage, bytes]:
        conn, _, resp = self.open(path, timeout, extra)
        try:
            return resp.status, resp.headers, resp.read()
        finally:
            conn.close()


def _abort(sock: Optional[socket.socket]) -> None:
    if sock is None:
        return
    try:
        sock.shutdown(socket.SHUT_RDWR)
    except OSError:
        pass
    try:
        sock.close()
    except OSError:
        pass


def _error_message(body: bytes) -> str:
    text = body.decode("utf-8", "replace")
    try:
        m = json.loads(text)
        if isinstance(m, dict) and m.get("error") is not None:
            return str(m["error"])
    except ValueError:
        pass
    t = text.strip()
    return t[:512]


def _describe(e: BaseException) -> str:
    m = str(e)
    return m if m else type(e).__name__


def _int(v: object) -> int:
    return int(v) if isinstance(v, (int, float)) and not isinstance(v, bool) else 0


def diff(old: Mapping[str, str], new: Mapping[str, str]) -> Tuple[ConfigChange, ...]:
    """Key-by-key differences between two configurations, sorted by key."""
    out = []
    for k in sorted(set(old) | set(new)):
        ov, nv = old.get(k), new.get(k)
        if ov is None:
            out.append(ConfigChange(k, ChangeType.ADDED, None, nv))
        elif nv is None:
            out.append(ConfigChange(k, ChangeType.DELETED, ov, None))
        elif ov != nv:
            out.append(ConfigChange(k, ChangeType.MODIFIED, ov, nv))
    return tuple(out)


class DbolloClient:
    """Python client for the Dbollo configuration center.

    ::

        client = DbolloClient.start(
            server="http://dbollo.internal:8080", app="order-service", env="PRO",
            namespaces=["application", "risk-rules"],
            token=os.environ.get("DBOLLO_TOKEN"), cache_dir="/var/cache/dbollo")
        port = client.get_int("application", "server.port", 8080)
        client.add_change_listener(lambda e: print(e.namespace, e.changes))

    :meth:`start` loads every namespace before it returns. If the server
    cannot be reached, a namespace is loaded from the local cache instead,
    and the start fails only when there is no cache either. After that a
    background thread keeps one Server-Sent Events stream open (falling back
    to long polling when SSE cannot get through) and re-fetches a namespace
    as soon as the server reports a new release for this instance, which
    includes gray releases matched by IP, label or percentage.

    The client is thread-safe. Close it (or use it as a context manager) to
    stop the background threads; values stay readable afterwards.
    """

    def __init__(self, options: DbolloOptions, *, listener_executor: Optional[Executor] = None) -> None:
        """Prefer :meth:`start`; this constructor does no I/O."""
        self._opt = options
        self._http = _Http(options)
        self._auth_warned = False
        self._http.on_auth_warning = self._auth_warning
        self._cache = LocalCache(options.cache_dir, options.app, options.env, options.cluster)
        self._snaps: Dict[str, ConfigSnapshot] = {}
        self._etags: Dict[str, str] = {}
        self._listeners: List[Tuple[ChangeListener, frozenset]] = []
        self._listeners_lock = threading.Lock()
        self._refresh_lock = threading.Lock()
        self._apply_lock = threading.Lock()
        self._stop = threading.Event()
        self._sock_lock = threading.Lock()
        self._sock: Optional[socket.socket] = None
        self._connected = False
        self._transport: Optional[Transport] = None
        self._executor = listener_executor
        self._events: "queue.Queue[Optional[Tuple[ChangeListener, ConfigChangeEvent]]]" = queue.Queue()
        self._threads: List[threading.Thread] = []
        self._started = False

    # ------------------------------------------------------------- lifecycle

    @classmethod
    def start(cls, options: Optional[DbolloOptions] = None, *,
              listener_executor: Optional[Executor] = None, **kwargs: Any) -> "DbolloClient":
        """Loads every namespace (from the server, or from the local cache when
        the server is unreachable) and starts watching for changes.

        Pass a :class:`DbolloOptions` or its fields as keyword arguments.

        :raises DbolloError: if a namespace can be loaded from neither
        """
        if options is None:
            options = DbolloOptions(**kwargs)
        elif kwargs:
            raise TypeError("pass either options or keyword arguments, not both")
        c = cls(options, listener_executor=listener_executor)
        c._load_all()
        c._start_threads()
        log.info("dbollo: started %s", options)
        return c

    def _start_threads(self) -> None:
        self._started = True
        name = self._opt.app
        targets: List[Tuple[str, Callable[[], None]]] = [("dbollo-watch-" + name, self._watch_loop)]
        if self._executor is None:
            targets.append(("dbollo-listener-" + name, self._dispatch_loop))
        if self._opt.refresh_interval > 0:
            targets.append(("dbollo-refresh-" + name, self._refresh_loop))
        for tname, fn in targets:
            t = threading.Thread(target=fn, name=tname, daemon=True)
            self._threads.append(t)
            t.start()

    def close(self) -> None:
        """Stops the background threads. Values stay readable."""
        if self._stop.is_set():
            return
        self._stop.set()
        self._connected = False
        with self._sock_lock:
            sock, self._sock = self._sock, None
        _abort(sock)
        self._events.put(None)
        me = threading.current_thread()
        for t in self._threads:
            if t is not me:
                t.join(2.0)

    def __enter__(self) -> "DbolloClient":
        return self

    def __exit__(self, *exc: Any) -> None:
        self.close()

    # --------------------------------------------------------------- reading

    @property
    def options(self) -> DbolloOptions:
        return self._opt

    @property
    def namespaces(self) -> Tuple[str, ...]:
        """Namespaces in priority order."""
        return tuple(self._opt.namespaces)

    def get(self, namespace: str, key: str, default: Optional[str] = None) -> Optional[str]:
        """A value from one namespace, or ``default`` when the key is missing."""
        s = self._snaps.get(namespace)
        if s is None:
            return default
        v = s.configurations.get(key)
        return default if v is None else v

    def get_property(self, key: str, default: Optional[str] = None) -> Optional[str]:
        """Looks a key up in every properties namespace, in the configured order;
        the first one that has it wins."""
        for ns in self._opt.namespaces:
            s = self._snaps.get(ns)
            if s is not None and s.is_properties:
                v = s.configurations.get(key)
                if v is not None:
                    return v
        return default

    def get_int(self, namespace: str, key: str, default: int = 0) -> int:
        v = self.get(namespace, key)
        if v is None:
            return default
        try:
            return int(v.strip())
        except ValueError:
            log.warning("dbollo: %s/%s=%r is not an int, using %r", namespace, key, v, default)
            return default

    def get_float(self, namespace: str, key: str, default: float = 0.0) -> float:
        v = self.get(namespace, key)
        if v is None:
            return default
        try:
            return float(v.strip())
        except ValueError:
            log.warning("dbollo: %s/%s=%r is not a number, using %r", namespace, key, v, default)
            return default

    def get_bool(self, namespace: str, key: str, default: bool = False) -> bool:
        """``true``/``false`` (case-insensitive); anything else returns the default."""
        v = self.get(namespace, key)
        if v is None:
            return default
        t = v.strip().lower()
        if t == "true":
            return True
        if t == "false":
            return False
        log.warning("dbollo: %s/%s=%r is not a boolean, using %r", namespace, key, v, default)
        return default

    def get_content(self, namespace: str) -> Optional[str]:
        """The original text of a namespace: the document body for json, yaml and
        text namespaces, or the items rendered as a ``.properties`` file for
        properties namespaces. None when the namespace is unknown."""
        s = self._snaps.get(namespace)
        if s is None:
            return None
        if not s.is_properties:
            return s.content
        return "".join(f"{_escape_property(k, True)} = {_escape_property(v, False)}\n"
                       for k, v in s.configurations.items())

    def get_document(self, namespace: str) -> Any:
        """The parsed body of a json or yaml namespace (YAML needs PyYAML)."""
        s = self._snaps.get(namespace)
        return None if s is None else parse_document(s)

    def flatten(self, namespace: str) -> Dict[str, str]:
        """Flat keys of one namespace; json and yaml are expanded to ``a.b.c`` and ``list[0]``."""
        s = self._snaps.get(namespace)
        return {} if s is None else flatten(s)

    def as_dict(self) -> Dict[str, str]:
        """Every properties, json and yaml namespace merged into flat keys; for a key
        in several namespaces the one configured first wins. Text namespaces are left out."""
        out: Dict[str, str] = {}
        for ns in reversed(self._opt.namespaces):
            s = self._snaps.get(ns)
            if s is not None and s.format != "text":
                out.update(flatten(s))
        return out

    def get_snapshot(self, namespace: str) -> Optional[ConfigSnapshot]:
        """Everything known about a namespace (immutable)."""
        return self._snaps.get(namespace)

    @property
    def connected(self) -> bool:
        """Whether the change stream (or long polling) is currently working."""
        return self._connected

    @property
    def transport(self) -> Optional[Transport]:
        """The transport in use right now (SSE or LONG_POLLING)."""
        return self._transport

    # ------------------------------------------------------------- listeners

    def add_change_listener(self, listener: ChangeListener, *namespaces: str) -> ChangeListener:
        """Registers a listener for the given namespaces, or for all when none
        are given. Returns the listener, so it also works as a decorator.

        Listeners run one at a time on a background thread, in order; one that
        raises does not affect the others."""
        if not callable(listener):
            raise TypeError("listener must be callable")
        with self._listeners_lock:
            self._listeners = self._listeners + [(listener, frozenset(namespaces))]
        return listener

    def on_change(self, *namespaces: str) -> Callable[[ChangeListener], ChangeListener]:
        """Decorator form: ``@client.on_change("application")``."""
        def deco(fn: ChangeListener) -> ChangeListener:
            return self.add_change_listener(fn, *namespaces)
        return deco

    def remove_change_listener(self, listener: ChangeListener) -> None:
        with self._listeners_lock:
            self._listeners = [r for r in self._listeners if r[0] is not listener]

    # --------------------------------------------------------------- control

    def refresh(self) -> None:
        """Re-fetches every namespace now and applies any change; normally not
        needed because pushes arrive within milliseconds.

        :raises DbolloError: if a namespace cannot be fetched
        """
        failed = []
        for ns in self._opt.namespaces:
            try:
                self._refresh_namespace(ns)
            except (OSError, DbolloError, ValueError) as e:
                failed.append(f"{ns}: {_describe(e)}")
        if failed:
            raise DbolloError(f"dbollo: refresh failed for {failed}")

    # ------------------------------------------------------------- internals

    def _load_all(self) -> None:
        failures = []
        for ns in self._opt.namespaces:
            try:
                s = self._fetch(ns, False)
                assert s is not None
                self._snaps[ns] = s
            except (OSError, DbolloError, ValueError) as e:
                cached = self._read_cache(ns)
                if cached is None:
                    hint = " (no local cache)" if self._cache.enabled else " (cache disabled)"
                    failures.append(f"{ns}: {_describe(e)}{hint}")
                    continue
                what = "server refused the client token" if isinstance(e, HttpStatusError) and e.status == 401 \
                    else "server unavailable"
                log.warning("dbollo: %s for %s, using cached v%d: %s", what, ns, cached.version, _describe(e))
                self._snaps[ns] = cached
        if failures:
            o = self._opt
            raise DbolloError(f"dbollo: cannot load {o.app}/{o.env}/{o.cluster} " + "; ".join(failures))

    def _read_cache(self, ns: str) -> Optional[ConfigSnapshot]:
        if not self._cache.enabled:
            return None
        try:
            return self._cache.read(ns)
        except (OSError, ValueError):
            return None

    def _client_query(self) -> List[Tuple[str, str]]:
        q = [("instance", self._opt.instance_id or "")]
        if self._opt.ip:
            q.append(("ip", self._opt.ip))
        if self._opt.labels:
            q.append(("labels", ",".join(self._opt.labels)))
        if self._opt.tag:
            q.append(("tag", self._opt.tag))
        return q

    def _watch_query(self) -> str:
        o = self._opt
        q = self._client_query() + [("app", o.app), ("env", o.env), ("cluster", o.cluster)]
        parts = []
        for ns in o.namespaces:
            s = self._snaps.get(ns)
            parts.append(f"{ns}:{s.release_id if s else 0}")
        q.append(("ns", ",".join(parts)))
        return urlencode(q)

    def _fetch(self, ns: str, conditional: bool) -> Optional[ConfigSnapshot]:
        """Fetches one namespace. With ``conditional``, sends the last ETag and
        returns None on 304. Writes the local cache on success."""
        o = self._opt
        path = "/v1/configs/{}/{}/{}/{}?{}".format(
            quote(o.app, safe=""), quote(o.env, safe=""), quote(o.cluster, safe=""), quote(ns, safe=""),
            urlencode(self._client_query()))
        extra = {}
        etag = self._etags.get(ns)
        if conditional and etag:
            extra["If-None-Match"] = etag
        try:
            status, headers, body = self._http.get(path, o.request_timeout, extra)
        except socket.timeout as e:
            raise TimeoutError(f"request timed out after {o.request_timeout:g}s") from e
        if status == 304:
            return None
        if status != 200:
            raise HttpStatusError(status, _error_message(body))
        m = json.loads(body.decode("utf-8"))
        if not isinstance(m, dict):
            raise DbolloError("dbollo: unexpected response")
        cfg = m.get("configurations") or {}
        s = ConfigSnapshot(
            namespace=ns,
            format=str(m.get("format") or "properties"),
            release_id=_int(m.get("releaseId")),
            version=_int(m.get("version")),
            gray=m.get("gray") is True,
            configurations={str(k): "" if v is None else str(v) for k, v in cfg.items()},
            redacted=tuple(str(x) for x in (m.get("redacted") or ())),
            from_cache=False,
        )
        tag = headers.get("ETag")
        if tag:
            self._etags[ns] = tag
        if s.redacted:
            log.warning("dbollo: %s withheld secret keys %s; configure a client token to read them",
                        ns, list(s.redacted))
        try:
            self._cache.write(s)
        except OSError as e:
            log.warning("dbollo: cannot write cache for %s: %s", ns, _describe(e))
        return s

    def _refresh_namespace(self, ns: str, want: int = 0) -> None:
        """Fetch and apply under one lock so an older response never overwrites a newer one.

        With ``want`` (the release a change notification named), an answer that
        is still the release this client has is not accepted: it came from a
        replica that has not heard of the release yet, and _Behind is raised."""
        with self._refresh_lock:
            s = self._fetch(ns, True)
            cur = self._snaps.get(ns)
            if want and cur is not None and cur.release_id != want and (s is None or s.release_id == cur.release_id):
                raise _Behind(ns, want)
            if s is not None:
                self._apply(s)
            else:
                cur = self._snaps.get(ns)
                if cur is not None and cur.from_cache:
                    self._snaps[ns] = cur._with_from_cache(False)

    def _refresh_loop(self) -> None:
        while not self._stop.wait(self._opt.refresh_interval):
            for ns in self._opt.namespaces:
                if self._stop.is_set():
                    return
                try:
                    self._refresh_namespace(ns)
                except (OSError, DbolloError, ValueError) as e:
                    log.debug("dbollo: periodic refresh of %s failed: %s", ns, _describe(e))
                except Exception:  # pragma: no cover - defensive
                    log.exception("dbollo: periodic refresh of %s failed", ns)

    def _apply(self, s: ConfigSnapshot) -> None:
        with self._apply_lock:
            old = self._snaps.get(s.namespace)
            self._snaps[s.namespace] = s
            if old is not None and old.release_id == s.release_id and dict(old.configurations) == dict(s.configurations):
                return
            ev = ConfigChangeEvent(s.namespace, s.release_id, s.version, s.gray,
                                   diff(old.configurations if old else {}, s.configurations))
        log.info("dbollo: %s updated to v%d (release %d%s), %d key(s) changed",
                 s.namespace, s.version, s.release_id, ", gray" if s.gray else "", len(ev.changes))
        for listener, nss in self._listeners:
            if nss and s.namespace not in nss:
                continue
            if self._executor is not None:
                try:
                    self._executor.submit(self._call_listener, listener, ev)
                except RuntimeError as e:
                    log.warning("dbollo: cannot dispatch change event: %s", _describe(e))
            else:
                self._events.put((listener, ev))

    @staticmethod
    def _call_listener(listener: ChangeListener, ev: ConfigChangeEvent) -> None:
        try:
            listener(ev)
        except Exception:
            log.exception("dbollo: change listener failed for %s", ev.namespace)

    def _dispatch_loop(self) -> None:
        while True:
            item = self._events.get()
            if item is None:
                return
            self._call_listener(*item)

    # ------------------------------------------------------------------ watch

    def _watch_loop(self) -> None:
        backoff = _MIN_BACKOFF
        sse_blocked_until = 0.0
        broken_streams = 0
        while not self._stop.is_set():
            mode = self._opt.transport
            if mode == Transport.AUTO:
                mode = Transport.LONG_POLLING if time.monotonic() < sse_blocked_until else Transport.SSE
            self._transport = mode
            try:
                if mode == Transport.SSE:
                    received = self._watch_sse()
                    self._connected = False
                    if self._stop.is_set():
                        return
                    if not received:
                        raise OSError(_NO_DATA)
                    broken_streams = 0
                    backoff = _MIN_BACKOFF
                    log.debug("dbollo: event stream ended; reconnecting")
                    self._stop.wait(_jitter(_MIN_BACKOFF))
                else:
                    self._long_poll_once()
                    backoff = _MIN_BACKOFF
            except Exception as e:  # noqa: BLE001 - the loop must survive anything
                self._connected = False
                if self._stop.is_set():
                    return
                unusable = isinstance(e, _SseUnusable)
                broken = mode == Transport.SSE and (unusable or isinstance(e, _HeaderTimeout) or str(e) == _NO_DATA)
                if self._opt.transport == Transport.AUTO and broken:
                    broken_streams += 1
                    if unusable or broken_streams >= _BROKEN_STREAMS_BEFORE_FALLBACK:
                        broken_streams = 0
                        sse_blocked_until = time.monotonic() + self._opt.sse_retry_after
                        log.warning("dbollo: event stream unusable (%s); using long polling for %gs",
                                    _describe(e), self._opt.sse_retry_after)
                        continue
                level = logging.ERROR if isinstance(e, HttpStatusError) and e.status == 401 else logging.WARNING
                log.log(level, "dbollo: %s watch failed: %s; retrying in %gs", mode.value, _describe(e), backoff)
                self._stop.wait(_jitter(backoff))
                backoff = min(backoff * 2, self._opt.max_backoff)

    def _auth_warning(self, warning: str) -> None:
        if self._auth_warned:
            return
        self._auth_warned = True
        log.warning("dbollo: app %s served this client without a valid token (%s). Set the token option to a client "
                    "token from the console (app settings > access tokens) before the app switches to enforce",
                    self._opt.app, warning)

    def _set_sock(self, sock: Optional[socket.socket]) -> bool:
        with self._sock_lock:
            if sock is not None and self._stop.is_set():
                return False
            self._sock = sock
            return True

    def _watch_sse(self) -> bool:
        """Returns whether any data (including heartbeats) arrived before the stream ended."""
        o = self._opt
        conn, sock, resp = self._http.open("/v1/watch?" + self._watch_query(), o.request_timeout,
                                           {"Accept": "text/event-stream", "Cache-Control": "no-cache"},
                                           self._set_sock)
        try:
            st = resp.status
            if st != 200:
                body = resp.read(512)
                if st in (404, 405, 406, 501):
                    raise _SseUnusable(f"HTTP {st}")
                raise HttpStatusError(st, _error_message(body))
            ct = (resp.headers.get("Content-Type") or "").lower().strip()
            if not ct.startswith("text/event-stream"):
                raise _SseUnusable(f"unexpected content type {ct}")
            sock.settimeout(o.sse_idle_timeout)
            any_data = False
            event: Optional[str] = None
            data: List[str] = []
            while True:
                try:
                    raw = resp.readline()
                except socket.timeout as e:
                    raise OSError(f"no data on the event stream for {o.sse_idle_timeout:g}s") from e
                except (OSError, ValueError, http.client.HTTPException):
                    if self._stop.is_set():
                        return True
                    raise
                if not raw:
                    return any_data
                if not any_data:
                    any_data = True
                    self._connected = True
                line = raw.decode("utf-8", "replace").rstrip("\r\n")
                if line == "":
                    if event == "change" and data:
                        self._handle_notifications("\n".join(data))
                    event, data = None, []
                    continue
                if line.startswith(":"):
                    continue
                field, sep, value = line.partition(":")
                if sep and value.startswith(" "):
                    value = value[1:]
                if field == "event":
                    event = value
                elif field == "data":
                    data.append(value)
        finally:
            self._set_sock(None)
            conn.close()
            _abort(sock)

    def _long_poll_once(self) -> None:
        o = self._opt
        secs = max(1, int(o.long_poll_timeout))
        conn, sock, resp = self._http.open(f"/v1/notifications?{self._watch_query()}&timeout={secs}",
                                           o.long_poll_timeout + 15, None, self._set_sock)
        try:
            body = resp.read()
            if resp.status == 304:
                self._connected = True
                return
            if resp.status != 200:
                raise HttpStatusError(resp.status, _error_message(body))
            self._connected = True
            self._handle_notifications(body.decode("utf-8", "replace"))
        finally:
            self._set_sock(None)
            conn.close()

    def _handle_notifications(self, text: str) -> None:
        """Re-fetches the namespaces a notification names. A fetch that fails,
        or that a replica not yet aware of the release answers with the release
        this client already has, is retried twice after a short wait; then the
        error is re-raised so the stream reconnects and the server, which then
        sees our older release id again, re-sends the notification."""
        try:
            v = json.loads(text)
        except ValueError as e:
            log.warning("dbollo: ignoring malformed notification: %s", _describe(e))
            return
        if not isinstance(v, list):
            return
        wanted: Dict[str, int] = {}
        for item in v:
            if isinstance(item, dict) and item.get("namespace") is not None:
                ns = str(item["namespace"])
                if ns in self._opt.namespaces:
                    try:
                        wanted[ns] = int(item.get("releaseId") or 0)
                    except (TypeError, ValueError):
                        wanted[ns] = 0
        for ns, want in wanted.items():
            attempt = 1
            while True:
                try:
                    self._refresh_namespace(ns, want)
                    break
                except (OSError, DbolloError, ValueError) as e:
                    if self._stop.is_set() or attempt >= _REFETCH_TRIES:
                        raise
                    log.debug("dbollo: refetch %s failed (try %d of %d): %s", ns, attempt, _REFETCH_TRIES, _describe(e))
                    self._stop.wait(_jitter(_REFETCH_WAIT * 2 ** (attempt - 1)))
                    attempt += 1


#: Quick re-fetches after a change notification before reconnecting.
_REFETCH_TRIES = 3
_REFETCH_WAIT = 0.2


class _Behind(DbolloError):
    """A change notification named a release the server's answer does not have yet."""

    def __init__(self, ns: str, want: int) -> None:
        super().__init__("dbollo: %s: the server answered with the release this client already has, not the notified release %d" % (ns, want))


def _jitter(seconds: float) -> float:
    return seconds + random.uniform(0, max(0.001, seconds / 5))


def _escape_property(s: str, key: bool) -> str:
    out = []
    for i, c in enumerate(s):
        if c == "\\":
            out.append("\\\\")
        elif c == "\n":
            out.append("\\n")
        elif c == "\r":
            out.append("\\r")
        elif c == "\t":
            out.append("\\t")
        elif c in "=:#!":
            out.append("\\" + c if key else c)
        elif c == " ":
            out.append("\\ " if key or i == 0 else " ")
        else:
            out.append(c)
    return "".join(out)


__all__ = ["DbolloClient", "ChangeListener", "diff"]
