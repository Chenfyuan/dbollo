"""Python client for the Dbollo configuration center (大菠萝配置中心).

Thread-based :class:`DbolloClient` and asyncio :class:`AsyncDbolloClient`,
with Server-Sent Events push (falling back to long polling), local cache
fallback compatible with the Go and Java SDKs, change listeners, gray
labels and access tokens. No third-party dependencies; YAML namespaces can
be parsed and flattened when PyYAML is installed.
"""

__version__ = "1.0.0"

from ._types import (  # noqa: E402
    CONTENT_KEY,
    ChangeType,
    ConfigChange,
    ConfigChangeEvent,
    ConfigSnapshot,
    DbolloError,
    DbolloOptions,
    HttpStatusError,
    Transport,
)
from ._flatten import flatten, parse_document  # noqa: E402
from ._client import ChangeListener, DbolloClient  # noqa: E402
from ._aio import AsyncChangeListener, AsyncDbolloClient  # noqa: E402

__all__ = [
    "__version__",
    "AsyncChangeListener",
    "AsyncDbolloClient",
    "CONTENT_KEY",
    "ChangeListener",
    "ChangeType",
    "ConfigChange",
    "ConfigChangeEvent",
    "ConfigSnapshot",
    "DbolloClient",
    "DbolloError",
    "DbolloOptions",
    "HttpStatusError",
    "Transport",
    "flatten",
    "parse_document",
]
