"""Last known config per namespace, one JSON file each.

The file name and layout match the Go and Java SDKs
(``app+env+cluster+ns.json`` with fields namespace, format, releaseId,
version, gray, configurations), so all SDKs can share a cache directory.
"""

from __future__ import annotations

import json
import os
from typing import Optional

from ._types import ConfigSnapshot


class LocalCache:
    def __init__(self, directory: Optional[str], app: str, env: str, cluster: str) -> None:
        self.dir = directory
        self._prefix = f"{app}+{env}+{cluster}+"

    @property
    def enabled(self) -> bool:
        return self.dir is not None

    def path(self, ns: str) -> str:
        assert self.dir is not None
        name = (self._prefix + ns + ".json").replace("/", "_").replace("\\", "_")
        return os.path.join(self.dir, name)

    def write(self, s: ConfigSnapshot) -> None:
        if self.dir is None:
            return
        if not os.path.isdir(self.dir):
            os.makedirs(self.dir, mode=0o700, exist_ok=True)
        data = {
            "namespace": s.namespace,
            "format": s.format,
            "releaseId": s.release_id,
            "version": s.version,
            "gray": s.gray,
            "configurations": dict(s.configurations),
        }
        target = self.path(s.namespace)
        tmp = target + ".tmp"
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        try:
            os.write(fd, json.dumps(data, ensure_ascii=False, separators=(",", ":")).encode("utf-8"))
        finally:
            os.close(fd)
        try:
            os.chmod(tmp, 0o600)
        except OSError:
            pass
        os.replace(tmp, target)

    def read(self, ns: str) -> ConfigSnapshot:
        if self.dir is None:
            raise OSError("cache disabled")
        with open(self.path(ns), encoding="utf-8") as f:
            m = json.load(f)
        if not isinstance(m, dict):
            raise ValueError("cache file does not hold an object")
        cfg = m.get("configurations") or {}
        return ConfigSnapshot(
            namespace=ns,
            format=str(m.get("format") or "properties"),
            release_id=_int(m.get("releaseId")),
            version=_int(m.get("version")),
            gray=m.get("gray") is True,
            configurations={str(k): "" if v is None else str(v) for k, v in cfg.items()},
            redacted=(),
            from_cache=True,
        )


def _int(v: object) -> int:
    return int(v) if isinstance(v, (int, float)) and not isinstance(v, bool) else 0
