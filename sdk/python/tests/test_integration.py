"""Integration tests against a real Dbollo server (set DBOLLO_SERVER_BINARY)."""

from __future__ import annotations

import queue
import statistics
import time
from pathlib import Path

import pytest

from dbollo import AsyncDbolloClient, DbolloClient, DbolloError, Transport

from .dbollo_test_server import DbolloTestServer
from .test_client import poll, until

pytestmark = pytest.mark.integration
WAIT = 10.0


@pytest.fixture(scope="module")
def server(tmp_path_factory):
    s = DbolloTestServer(tmp_path_factory.mktemp("dbollo") / "server")
    # "shop" lets tokenless clients in (they get everything but secrets);
    # new apps enforce client auth by default, see the client auth tests
    s.create_app("shop", client_auth="off")
    s.set_item("shop", "DEV", "application", "greeting", "hello")
    s.set_item("shop", "DEV", "application", "pool.size", "8")
    s.set_item("shop", "DEV", "application", "db.password", "s3cret", secret=True)
    s.publish("shop", "DEV", "application")
    s.create_namespace("shop", "rules", "yaml")
    s.set_text("shop", "DEV", "rules", "limits:\n  qps: 100\n")
    s.publish("shop", "DEV", "rules")
    s.create_namespace("shop", "flags", "json")
    s.set_text("shop", "DEV", "flags", '{"newCheckout": true}')
    s.publish("shop", "DEV", "flags")
    yield s
    s.stop()


def opts(server: DbolloTestServer, cache: Path | None, **kw):
    args = dict(server=server.url, app="shop", env="DEV", namespaces=["application", "rules", "flags"],
                cache_dir=str(cache) if cache else None, max_backoff=0.5)
    args.update(kw)
    return args


def report(capsys, msg: str) -> None:
    with capsys.disabled():
        print(f"\n[it] {msg}")


def test_gray_release_by_label_reaches_only_matching_instances(server, tmp_path, capsys):
    token = server.create_client_token("shop")
    with DbolloClient.start(**opts(server, tmp_path / "c1", token=token, labels=["canary"], instance_id="canary-1")) as canary, \
            DbolloClient.start(**opts(server, tmp_path / "c2", instance_id="stable-1")) as stable:
        assert canary.get("application", "greeting") == "hello"
        assert canary.get("application", "db.password") == "s3cret", "token unlocks secrets"
        assert stable.get("application", "db.password") is None, "no token, secret withheld"
        assert stable.get_snapshot("application").redacted == ("db.password",)
        assert canary.get_content("rules") == "limits:\n  qps: 100\n"
        assert canary.get_content("flags") == '{"newCheckout": true}'
        assert canary.flatten("rules") == {"limits.qps": "100"}
        assert canary.as_dict()["newCheckout"] == "true"

        canary_events: queue.Queue = queue.Queue()
        stable_events: queue.Queue = queue.Queue()
        canary.add_change_listener(canary_events.put)
        stable.add_change_listener(stable_events.put)
        until(lambda: canary.connected and stable.connected, "both connected", WAIT)
        assert canary.transport == Transport.SSE

        server.set_item("shop", "DEV", "application", "greeting", "hi")
        start = time.perf_counter()
        server.publish_gray_to_labels("shop", "DEV", "application", "canary")
        e = poll(canary_events, WAIT)
        ms = (time.perf_counter() - start) * 1000
        assert e is not None, "canary got the gray release"
        report(capsys, f"python: gray publish -> canary callback: {ms:.1f} ms")
        assert e.gray
        assert [(c.key, c.type.value, c.old_value, c.new_value) for c in e.changes] == [("greeting", "modified", "hello", "hi")]
        assert canary.get("application", "greeting") == "hi"
        assert poll(stable_events, 0.5) is None, "stable instance is outside the gray rule"
        assert stable.get("application", "greeting") == "hello"

        server.promote_gray("shop", "DEV", "application")
        promoted = poll(stable_events, WAIT)
        assert promoted is not None, "promotion reaches everyone"
        assert stable.get("application", "greeting") == "hi"
        assert not promoted.gray
        canary_promoted = poll(canary_events, WAIT)
        assert canary_promoted is not None, "canary moves from the gray release to the main one"
        assert canary_promoted.changes == (), "same values, new release"

        server.set_text("shop", "DEV", "rules", "limits:\n  qps: 300\n")
        server.publish("shop", "DEV", "rules")
        until(lambda: stable.get_content("rules") == "limits:\n  qps: 300\n", "yaml update", WAIT)
        assert stable.flatten("rules") == {"limits.qps": "300"}


def test_push_latency(server, tmp_path, capsys):
    with DbolloClient.start(**opts(server, None, namespaces=["application"])) as c:
        events: queue.Queue = queue.Queue()
        c.add_change_listener(events.put)
        until(lambda: c.connected, "connected", WAIT)
        samples = []
        for i in range(20):
            server.set_item("shop", "DEV", "application", "latency.probe", str(i))
            start = time.perf_counter()
            server.publish("shop", "DEV", "application")
            e = poll(events, WAIT)
            assert e is not None and e.is_changed("latency.probe")
            samples.append((time.perf_counter() - start) * 1000)
        samples.sort()
        report(capsys, f"python: publish -> callback over {len(samples)} releases: "
                       f"median {statistics.median(samples):.1f} ms, max {samples[-1]:.1f} ms")
        assert statistics.median(samples) < 500


def test_long_polling_works_against_the_real_server(server):
    with DbolloClient.start(**opts(server, None, namespaces=["application"], transport=Transport.LONG_POLLING,
                                   long_poll_timeout=2)) as c:
        events: queue.Queue = queue.Queue()
        c.add_change_listener(events.put)
        until(lambda: c.connected, "polling", WAIT)
        time.sleep(0.3)
        server.set_item("shop", "DEV", "application", "pool.size", "16")
        server.publish("shop", "DEV", "application")
        e = poll(events, WAIT)
        assert e is not None and e.is_changed("pool.size")
        assert c.get_int("application", "pool.size") == 16


def test_async_client_against_the_real_server(server):
    import asyncio

    async def main():
        async with await AsyncDbolloClient.start(**opts(server, None, namespaces=["application"])) as c:
            it = c.changes()
            nxt = asyncio.ensure_future(it.__anext__())
            while not c.connected:
                await asyncio.sleep(0.02)
            await asyncio.to_thread(server.set_item, "shop", "DEV", "application", "greeting", "async")
            await asyncio.to_thread(server.publish, "shop", "DEV", "application")
            e = await asyncio.wait_for(nxt, WAIT)
            assert e.is_changed("greeting")
            assert c.get("application", "greeting") == "async"

    asyncio.run(main())


def test_new_apps_require_a_client_token_by_default(server, tmp_path):
    server.create_app("locked")  # the server's default: enforce
    server.set_item("locked", "DEV", "application", "k", "v")
    server.set_item("locked", "DEV", "application", "pw", "s3cret", secret=True)
    server.publish("locked", "DEV", "application")
    with pytest.raises(DbolloError) as e:
        DbolloClient.start(server=server.url, app="locked", env="DEV")
    assert "HTTP 401" in str(e.value) and "访问令牌" in str(e.value)
    token = server.create_client_token("locked")
    with DbolloClient.start(server=server.url, app="locked", env="DEV", token=token, cache_dir=str(tmp_path)) as c:
        assert c.get("application", "k") == "v"
        assert c.get("application", "pw") == "s3cret"
        until(lambda: c.connected, "connected with a token", WAIT)
    for transport in (Transport.SSE, Transport.LONG_POLLING):
        with DbolloClient.start(server=server.url, app="locked", env="DEV", token=token, transport=transport, long_poll_timeout=1) as c:
            until(lambda: c.connected, f"{transport.value} connected with a token", WAIT)
            server.set_item("locked", "DEV", "application", "k", "v-" + transport.value)
            server.publish("locked", "DEV", "application")
            until(lambda: c.get("application", "k") == "v-" + transport.value, f"{transport.value} push", WAIT)


def test_warn_mode_serves_tokenless_clients_and_logs_once(server, caplog):
    server.create_app("watched", client_auth="warn")
    server.set_item("watched", "DEV", "application", "k", "v")
    server.publish("watched", "DEV", "application")
    with caplog.at_level("WARNING", logger="dbollo"):
        with DbolloClient.start(server=server.url, app="watched", env="DEV") as c:
            assert c.get("application", "k") == "v"
            until(lambda: c.connected, "connected", WAIT)
            c.refresh()
    warnings = [r for r in caplog.records if "without a valid token" in r.getMessage()]
    assert len(warnings) == 1, [r.getMessage() for r in caplog.records]
    # switching the app to enforce shuts tokenless clients out
    server.set_client_auth("watched", "enforce")
    with pytest.raises(DbolloError) as e:
        DbolloClient.start(server=server.url, app="watched", env="DEV")
    assert "HTTP 401" in str(e.value)


def test_survives_server_outage_starts_from_cache_and_resyncs(server, tmp_path):
    cache = tmp_path / "outage-cache"
    try:
        with DbolloClient.start(**opts(server, cache)) as running:
            events: queue.Queue = queue.Queue()
            running.add_change_listener(events.put)
            until(lambda: running.connected, "connected", WAIT)
            before = running.get("application", "greeting")

            server.stop()
            until(lambda: not running.connected, "noticed the outage", WAIT)
            assert running.get("application", "greeting") == before, "values stay readable"

            # a fresh application instance starts while the server is down
            with DbolloClient.start(**opts(server, cache)) as cold:
                assert cold.get_snapshot("application").from_cache
                assert cold.get("application", "greeting") == before
                assert cold.get_content("flags") == '{"newCheckout": true}'

            server.restart()
            until(lambda: running.connected, "reconnected after restart", 15)
            server.set_item("shop", "DEV", "application", "greeting", "back")
            server.publish("shop", "DEV", "application")
            until(lambda: running.get("application", "greeting") == "back", "update after restart", WAIT)
            assert poll(events, 5) is not None
    finally:
        if server.proc is None or server.proc.poll() is not None:
            server.restart()
