from __future__ import annotations

import json
import os
import queue
import stat
import threading
import time
from pathlib import Path
from typing import Callable, Iterator, List

import pytest

from dbollo import (
    ChangeType,
    ConfigChange,
    ConfigChangeEvent,
    DbolloClient,
    DbolloError,
    DbolloOptions,
    Transport,
)

from .fake_server import FakeDbollo

WAIT = 5.0


def until(cond: Callable[[], bool], what: str, timeout: float = WAIT) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if cond():
            return
        time.sleep(0.02)
    raise AssertionError(f"timed out waiting for {what}")


@pytest.fixture
def fake() -> Iterator[FakeDbollo]:
    f = FakeDbollo()
    f.publish("application", {"greeting": "hello", "server.port": "8080", "feature.on": "true"})
    f.publish("shared", {"timeout.ms": "250", "greeting": "shared-hello"})
    f.publish("rules", {"content": "limits:\n  qps: 100\n"}, "yaml")
    yield f
    f.close()


@pytest.fixture
def clients() -> Iterator[List[DbolloClient]]:
    out: List[DbolloClient] = []
    yield out
    for c in out:
        c.close()


@pytest.fixture
def start(fake: FakeDbollo, clients: List[DbolloClient], tmp_path: Path) -> Callable[..., DbolloClient]:
    def _start(*namespaces: str, **kw: object) -> DbolloClient:
        args = dict(server=fake.url, app="shop", env="DEV", namespaces=list(namespaces),
                    instance_id="unit-1", cache_dir=str(tmp_path / "cache"), max_backoff=0.2)
        args.update(kw)
        c = DbolloClient.start(**args)  # type: ignore[arg-type]
        clients.append(c)
        return c
    return _start


def collect(c: DbolloClient, *ns: str) -> "queue.Queue[ConfigChangeEvent]":
    q: "queue.Queue[ConfigChangeEvent]" = queue.Queue()
    c.add_change_listener(q.put, *ns)
    return q


def poll(q: "queue.Queue[ConfigChangeEvent]", timeout: float = WAIT):
    try:
        return q.get(timeout=timeout)
    except queue.Empty:
        return None


def test_loads_namespaces_with_identity_and_token(fake, start):
    c = start("application", "shared", "rules", token="dbk_test", labels=["canary", "blue"], ip="10.0.0.7")

    assert c.get("application", "greeting") == "hello"
    assert c.get_int("application", "server.port") == 8080
    assert c.get_bool("application", "feature.on") is True
    assert c.get_float("shared", "timeout.ms") == 250.0
    assert c.get_int("application", "missing", 7) == 7
    assert c.get_int("application", "greeting", 3) == 3, "non-numeric falls back to default"
    assert c.get("application", "missing", "dflt") == "dflt"
    # first properties namespace wins; yaml namespaces are not searched
    assert c.get_property("greeting") == "hello"
    assert c.get_property("timeout.ms") == "250"
    assert c.get_property("nope", "x") == "x"
    assert c.get_content("rules") == "limits:\n  qps: 100\n"
    assert c.get_snapshot("rules").format == "yaml"
    assert c.get_snapshot("application").from_cache is False
    assert c.get_snapshot("unknown") is None

    first = fake.requests[0]
    assert first.path == "/v1/configs/shop/DEV/default/application"
    assert first.authorization == "Bearer dbk_test"
    assert first.user_agent.startswith("dbollo-python/")
    assert "instance=unit-1" in first.query
    assert "labels=canary%2Cblue" in first.query
    assert "ip=10.0.0.7" in first.query


def test_sse_change_updates_values_and_notifies_listeners(fake, start):
    c = start("application", "rules")

    def broken(_e):
        raise RuntimeError("a broken listener must not stop the others")

    c.add_change_listener(broken)
    events = collect(c)
    rules_only = collect(c, "rules")
    until(lambda: c.connected, "stream connected")
    assert c.transport == Transport.SSE

    rid = fake.publish("application", {"server.port": "9090", "greeting": "hello", "new.key": "x"})

    e = poll(events)
    assert e is not None, "change event"
    assert e.namespace == "application"
    assert e.release_id == rid
    assert e.changes == (
        ConfigChange("feature.on", ChangeType.DELETED, "true", None),
        ConfigChange("new.key", ChangeType.ADDED, None, "x"),
        ConfigChange("server.port", ChangeType.MODIFIED, "8080", "9090"),
    )
    assert e.is_changed("server.port") and not e.is_changed("greeting")
    assert e.changed_keys == ("feature.on", "new.key", "server.port")
    assert c.get("application", "server.port") == "9090"
    assert poll(rules_only, 0.2) is None, "namespace filter"

    fake.publish("rules", {"content": "limits:\n  qps: 200\n"}, "yaml")
    r = poll(rules_only)
    assert r is not None
    assert r.changes == (ConfigChange("content", ChangeType.MODIFIED, "limits:\n  qps: 100\n", "limits:\n  qps: 200\n"),)
    assert c.get_content("rules") == "limits:\n  qps: 200\n"


def test_decorator_and_remove_listener(fake, start):
    c = start("application")
    seen: List[str] = []

    @c.on_change("application")
    def on_app(e):
        seen.append(e.namespace)

    other = collect(c)
    until(lambda: c.connected, "connected")
    fake.publish("application", {"greeting": "one"})
    assert poll(other) is not None
    until(lambda: seen == ["application"], "decorated listener")

    c.remove_change_listener(on_app)
    fake.publish("application", {"greeting": "two"})
    assert poll(other) is not None
    time.sleep(0.1)
    assert seen == ["application"]


def test_falls_back_to_long_polling_when_sse_is_unavailable(fake, start):
    fake.sse_enabled = False
    c = start("application")
    events = collect(c)
    until(lambda: c.transport == Transport.LONG_POLLING and c.connected, "long polling")

    fake.publish("application", {"greeting": "polled"})

    assert poll(events) is not None
    assert c.get("application", "greeting") == "polled"
    assert any(s.path == "/v1/notifications" and "timeout=" in s.query for s in fake.requests)


def test_long_polling_only_never_opens_a_stream(fake, start):
    c = start("application", transport=Transport.LONG_POLLING)
    events = collect(c)
    until(lambda: c.connected, "polling")
    fake.publish("application", {"greeting": "lp"})
    assert poll(events) is not None
    assert fake.watch_calls == 0


def test_reconnects_and_catches_up_on_changes_missed_while_disconnected(fake, start):
    c = start("application")
    events = collect(c)
    until(lambda: fake.open_streams == 1, "stream open")

    fake.sse_enabled = False  # reconnects fail with 404 for a moment...
    fake.drop_streams()
    fake.publish("application", {"greeting": "missed"})
    # ...but AUTO mode moves to long polling, which still sees it
    assert poll(events) is not None, "change published while the stream was down"
    assert c.get("application", "greeting") == "missed"


def test_stream_resends_known_release_ids_on_reconnect(fake, start):
    c = start("application", transport="sse")
    events = collect(c)
    until(lambda: fake.open_streams == 1, "stream open")
    known = c.get_snapshot("application").release_id

    fake.drop_streams()
    until(lambda: fake.watch_calls >= 2, "reconnect")
    watches = [s for s in fake.requests if s.path == "/v1/watch"]
    assert all(f"ns=application%3A{known}" in s.query for s in watches)
    fake.publish("application", {"greeting": "after-reconnect"})
    assert poll(events) is not None


@pytest.mark.parametrize("behind", [1, 5])
def test_fetch_answered_by_a_lagging_replica_does_not_stick(fake, start, behind):
    c = start("application", transport=Transport.SSE, refresh_interval=0)
    events = collect(c)
    until(lambda: c.connected, "stream connected")
    fake.behind = behind
    fake.publish("application", {"greeting": "new"})
    assert poll(events) is not None, "change applied"
    assert c.get("application", "greeting") == "new"


def test_refresh_uses_etags_and_fires_nothing_when_unchanged(fake, start):
    c = start("application", transport=Transport.LONG_POLLING)
    events = collect(c)
    c.refresh()
    c.refresh()
    assert fake.not_modified == 2
    assert any(s.if_none_match for s in fake.requests)
    assert poll(events, 0.2) is None


def test_listener_executor_is_used(fake, start):
    from concurrent.futures import ThreadPoolExecutor

    ex = ThreadPoolExecutor(1, thread_name_prefix="custom")
    names: "queue.Queue[str]" = queue.Queue()
    c = start("application", listener_executor=ex)
    c.add_change_listener(lambda e: names.put(threading.current_thread().name))
    until(lambda: c.connected, "connected")
    fake.publish("application", {"greeting": "x"})
    assert names.get(timeout=WAIT).startswith("custom")
    ex.shutdown()


def test_starts_from_local_cache_when_server_is_down(fake, start, tmp_path):
    cache = tmp_path / "cache"
    with DbolloClient.start(server=fake.url, app="shop", env="DEV", namespaces=["application", "rules"],
                            cache_dir=str(cache)) as first:
        assert first.get("application", "greeting") == "hello"
    f = cache / "shop+DEV+default+application.json"
    assert f.exists()
    if os.name == "posix":
        assert stat.S_IMODE(f.stat().st_mode) == 0o600
    on_disk = json.loads(f.read_text("utf-8"))
    assert list(on_disk) == ["namespace", "format", "releaseId", "version", "gray", "configurations"]
    assert on_disk["namespace"] == "application" and on_disk["format"] == "properties"

    url = fake.url
    fake.close()
    c = start("application", "rules", server=url)
    assert c.get("application", "greeting") == "hello"
    assert c.get_content("rules") == "limits:\n  qps: 100\n"
    assert c.get_snapshot("application").from_cache is True
    assert c.connected is False


def test_reads_cache_files_written_by_the_go_sdk(start, tmp_path):
    cache = tmp_path / "cache"
    cache.mkdir()
    # exactly what server/sdk/dbollo writes (json.Marshal of Snapshot)
    (cache / "shop+DEV+default+legacy.json").write_text(
        '{"namespace":"legacy","format":"properties","releaseId":42,"version":7,"gray":true,'
        '"configurations":{"a":"1","msg":"\\u4f60\\u597d\\n\\"q\\""}}', "utf-8")
    c = start("legacy")
    s = c.get_snapshot("legacy")
    assert s.from_cache and s.release_id == 42 and s.version == 7 and s.gray
    assert s.configurations["msg"] == '你好\n"q"'


def test_fails_when_neither_server_nor_cache_has_the_namespace(start):
    with pytest.raises(DbolloError) as e:
        start("nope")
    assert "nope: HTTP 404: namespace not found (no local cache)" in str(e.value)


def test_reports_the_servers_auth_error(fake, start):
    fake.forced_status = 401
    fake.forced_body = '{"error":"该应用要求客户端携带有效的 access token"}'
    with pytest.raises(DbolloError) as e:
        start("application", cache_dir=None)
    assert "HTTP 401: 该应用要求客户端携带有效的 access token" in str(e.value)
    assert "(cache disabled)" in str(e.value)


def test_renders_properties_namespaces_as_text(fake, start):
    fake.publish("weird", {"a key": "v=1", "b": " lead"})
    c = start("weird")
    assert c.get_content("weird") == "a\\ key = v=1\nb = \\ lead\n"


def test_close_is_quick_and_idempotent(fake, start):
    c = start("application")
    until(lambda: c.connected, "connected")
    t = time.monotonic()
    c.close()
    c.close()
    assert time.monotonic() - t < 2
    assert not c.connected
    assert c.get("application", "greeting") == "hello", "values stay readable"


def test_validates_options():
    with pytest.raises(ValueError):
        DbolloOptions(server="", app="a", env="b")
    with pytest.raises(ValueError):
        DbolloOptions(server="dbollo:8080", app="a", env="b")
    with pytest.raises(ValueError):
        DbolloOptions(server="http://x", app="a", env="b", max_backoff=0)
    o = DbolloOptions(server="http://x/", app="a", env="b", token="dbk_secret", namespaces="application, rules")
    assert o.server == "http://x"
    assert o.cluster == "default"
    assert o.namespaces == ("application", "rules")
    assert o.instance_id
    assert o.transport is Transport.AUTO
    assert "dbk_" not in repr(o)
    with pytest.raises(TypeError):
        DbolloClient.start(o, app="other")
