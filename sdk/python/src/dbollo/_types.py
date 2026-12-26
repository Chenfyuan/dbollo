"""Public data types of the Dbollo Python SDK."""

from __future__ import annotations

import enum
import os
import socket
import ssl
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import Iterable, Mapping, Optional, Sequence, Tuple

CONTENT_KEY = "content"
"""Key that holds the body of json, yaml and text namespaces."""


class DbolloError(Exception):
    """Raised when configuration cannot be loaded or refreshed."""


class HttpStatusError(DbolloError):
    """The server answered with an unexpected HTTP status."""

    def __init__(self, status: int, message: str = "") -> None:
        self.status = status
        self.message = message
        super().__init__(f"HTTP {status}" + (f": {message}" if message else ""))


class Transport(str, enum.Enum):
    """How the client learns about new releases."""

    AUTO = "auto"
    """Server-Sent Events, falling back to long polling when SSE cannot get through."""
    SSE = "sse"
    LONG_POLLING = "long-polling"


class ChangeType(str, enum.Enum):
    ADDED = "added"
    MODIFIED = "modified"
    DELETED = "deleted"


@dataclass(frozen=True)
class ConfigChange:
    """One changed key."""

    key: str
    type: ChangeType
    old_value: Optional[str]
    new_value: Optional[str]


@dataclass(frozen=True)
class ConfigChangeEvent:
    """Delivered to change listeners after a namespace was updated."""

    namespace: str
    release_id: int
    version: int
    gray: bool
    changes: Tuple[ConfigChange, ...]

    @property
    def changed_keys(self) -> Tuple[str, ...]:
        return tuple(c.key for c in self.changes)

    def is_changed(self, key: str) -> bool:
        return any(c.key == key for c in self.changes)

    def get_change(self, key: str) -> Optional[ConfigChange]:
        for c in self.changes:
            if c.key == key:
                return c
        return None


@dataclass(frozen=True)
class ConfigSnapshot:
    """One namespace as last received.

    ``configurations`` holds keys and values; json, yaml and text namespaces
    keep their body under ``content``. ``redacted`` lists secret keys the
    server withheld because the client sent no valid token. ``from_cache`` is
    true when the values came from the local cache file, not the server.
    """

    namespace: str
    format: str
    release_id: int
    version: int
    gray: bool
    configurations: Mapping[str, str]
    redacted: Tuple[str, ...] = ()
    from_cache: bool = False

    def __post_init__(self) -> None:
        object.__setattr__(self, "configurations", MappingProxyType(dict(sorted(self.configurations.items()))))
        object.__setattr__(self, "redacted", tuple(self.redacted or ()))
        object.__setattr__(self, "format", self.format or "properties")

    @property
    def is_properties(self) -> bool:
        return self.format == "properties"

    @property
    def content(self) -> Optional[str]:
        """The document body for json / yaml / text namespaces, or None."""
        return self.configurations.get(CONTENT_KEY)

    def _with_from_cache(self, cached: bool) -> "ConfigSnapshot":
        return ConfigSnapshot(self.namespace, self.format, self.release_id, self.version, self.gray,
                              self.configurations, self.redacted, cached)


def _default_instance_id() -> str:
    try:
        host = socket.gethostname()
    except OSError:
        host = os.environ.get("HOSTNAME", "unknown")
    return f"{host}-{os.getpid()}"


def _clean(values: Iterable[str]) -> Tuple[str, ...]:
    out = []
    for v in values:
        for part in str(v).split(","):
            part = part.strip()
            if part and part not in out:
                out.append(part)
    return tuple(out)


@dataclass(frozen=True)
class DbolloOptions:
    """Client settings. ``server``, ``app`` and ``env`` are required.

    All durations are in seconds.
    """

    server: str
    app: str
    env: str
    cluster: str = "default"
    namespaces: Sequence[str] = ("application",)
    """Namespaces in priority order (the first one wins in :meth:`DbolloClient.get_property`)."""
    token: Optional[str] = None
    """Client access token (``dbk_...``); needed for secret items or when the app requires auth."""
    instance_id: Optional[str] = None
    """Defaults to ``hostname-pid``."""
    ip: Optional[str] = None
    """Reported IP for IP gray rules; defaults to the address the server sees."""
    labels: Sequence[str] = ()
    """Gray labels such as ``canary``."""
    tag: Optional[str] = None
    """Follow a release tag (e.g. ``stable``) in every namespace that has it;
    namespaces without the tag serve their normal release."""
    cache_dir: Optional[str] = None
    """Directory for last known configs (shared format with the Go and Java SDKs); None disables it."""
    transport: Transport = Transport.AUTO
    connect_timeout: float = 5.0
    request_timeout: float = 10.0
    long_poll_timeout: float = 60.0
    sse_idle_timeout: float = 70.0
    """Reconnect when the event stream has been silent this long (the server pings every 20s)."""
    refresh_interval: float = 300.0
    """Background ETag check of every namespace; 0 disables it."""
    max_backoff: float = 30.0
    sse_retry_after: float = 300.0
    """In AUTO mode, how long to stay on long polling before trying SSE again."""
    ssl_context: Optional[ssl.SSLContext] = field(default=None, compare=False)

    def __post_init__(self) -> None:
        def req(name: str) -> str:
            v = getattr(self, name)
            if v is None or not str(v).strip():
                raise ValueError(f"dbollo: {name} is required")
            return str(v).strip()

        server = req("server").rstrip("/")
        if not (server.startswith("http://") or server.startswith("https://")):
            raise ValueError("dbollo: server must start with http:// or https://")
        object.__setattr__(self, "server", server)
        object.__setattr__(self, "app", req("app"))
        object.__setattr__(self, "env", req("env"))
        object.__setattr__(self, "cluster", (self.cluster or "").strip() or "default")
        ns = self.namespaces
        if isinstance(ns, str):
            ns = [ns]
        object.__setattr__(self, "namespaces", _clean(ns) or ("application",))
        labels = self.labels
        if isinstance(labels, str):
            labels = [labels]
        object.__setattr__(self, "labels", _clean(labels))
        object.__setattr__(self, "token", (self.token or "").strip() or None)
        object.__setattr__(self, "instance_id", (self.instance_id or "").strip() or _default_instance_id())
        object.__setattr__(self, "ip", (self.ip or "").strip() or None)
        object.__setattr__(self, "tag", (self.tag or "").strip() or None)
        if self.cache_dir is not None:
            object.__setattr__(self, "cache_dir", os.fspath(self.cache_dir))
        object.__setattr__(self, "transport", Transport(self.transport))
        for name in ("connect_timeout", "request_timeout", "long_poll_timeout", "sse_idle_timeout",
                     "max_backoff", "sse_retry_after"):
            v = float(getattr(self, name))
            if v <= 0:
                raise ValueError(f"dbollo: {name} must be positive")
            object.__setattr__(self, name, v)
        object.__setattr__(self, "refresh_interval", max(0.0, float(self.refresh_interval or 0)))

    def __repr__(self) -> str:
        return (f"DbolloOptions(server={self.server!r}, app={self.app!r}, env={self.env!r}, "
                f"cluster={self.cluster!r}, namespaces={list(self.namespaces)!r}, "
                f"instance_id={self.instance_id!r}, labels={list(self.labels)!r}, "
                f"token={'***' if self.token else None}, cache_dir={self.cache_dir!r}, "
                f"transport={self.transport.value!r})")

    __str__ = __repr__
