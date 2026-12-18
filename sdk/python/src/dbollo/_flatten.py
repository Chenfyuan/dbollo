"""Turns json and yaml namespaces into flat keys (``a.b.c``, ``list[0]``).

The rules match the Spring Boot starter of the Java SDK, so the same
namespace yields the same keys in every language.
"""

from __future__ import annotations

import datetime
import json
from typing import Any, Dict

from ._types import ConfigSnapshot, DbolloError


def parse_document(snapshot: ConfigSnapshot) -> Any:
    """Parses the body of a json or yaml namespace into Python objects.

    YAML needs PyYAML (``pip install "dbollo[yaml]"``). A YAML body with
    several documents returns a list of them.
    """
    body = snapshot.content
    if body is None or not body.strip():
        return None
    fmt = snapshot.format
    if fmt == "json":
        return json.loads(body)
    if fmt in ("yaml", "yml"):
        docs = [d for d in _yaml().safe_load_all(body) if d is not None]
        if not docs:
            return None
        return docs[0] if len(docs) == 1 else docs
    raise DbolloError(f"dbollo: namespace {snapshot.namespace} is {fmt}, not json or yaml")


def flatten(snapshot: ConfigSnapshot) -> Dict[str, str]:
    """Flat string keys and values of a namespace.

    properties namespaces are returned as they are; json and yaml documents
    are expanded; text namespaces give an empty dict.
    """
    if snapshot.is_properties:
        return dict(snapshot.configurations)
    body = snapshot.content
    if body is None or not body.strip():
        return {}
    out: Dict[str, str] = {}
    if snapshot.format == "json":
        root = json.loads(body)
        if not isinstance(root, dict):
            raise DbolloError("dbollo: a JSON namespace must hold an object at the top level")
        _walk("", root, out)
    elif snapshot.format in ("yaml", "yml"):
        # Later documents override earlier ones, as in Spring.
        for doc in _yaml().safe_load_all(body):
            if doc is None:
                continue
            if not isinstance(doc, dict):
                raise DbolloError("dbollo: a YAML namespace must hold a mapping at the top level")
            _walk("", doc, out)
    return out


def _yaml() -> Any:
    try:
        import yaml  # type: ignore[import-untyped]
    except ImportError as e:  # pragma: no cover - depends on the environment
        raise DbolloError('dbollo: YAML namespaces need PyYAML; install it with pip install "dbollo[yaml]"') from e
    return yaml


def _walk(path: str, node: Any, out: Dict[str, str]) -> None:
    if isinstance(node, dict):
        if not node and path:
            out[path] = ""
        for k, v in node.items():
            key = _scalar(k)
            _walk(f"{path}.{key}" if path else key, v, out)
    elif isinstance(node, list):
        if not node:
            out[path] = ""
        for i, v in enumerate(node):
            _walk(f"{path}[{i}]", v, out)
    else:
        out[path] = _scalar(node)


def _scalar(v: Any) -> str:
    if v is None:
        return ""
    if v is True:
        return "true"
    if v is False:
        return "false"
    if isinstance(v, float):
        return repr(v)
    if isinstance(v, (datetime.date, datetime.datetime)):
        return v.isoformat()
    return str(v)
