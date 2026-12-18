import asyncio
import threading

import pytest

from dbollo import AsyncDbolloClient, ConfigChangeEvent

from .fake_server import FakeDbollo


@pytest.fixture
def fake():
    f = FakeDbollo()
    f.publish("application", {"greeting": "hello", "pool.size": "10"})
    f.publish("flags", {"content": '{"newCheckout": true}'}, "json")
    yield f
    f.close()


async def wait_for(cond, what, timeout=5.0):
    loop = asyncio.get_running_loop()
    deadline = loop.time() + timeout
    while loop.time() < deadline:
        if cond():
            return
        await asyncio.sleep(0.02)
    raise AssertionError(f"timed out waiting for {what}")


def test_async_client_reads_and_delivers_on_the_loop(fake, tmp_path):
    async def main():
        loop_thread = threading.current_thread()
        async with await AsyncDbolloClient.start(server=fake.url, app="shop", env="DEV",
                                                 namespaces=["application", "flags"],
                                                 cache_dir=str(tmp_path)) as c:
            assert c.get_int("application", "pool.size") == 10
            assert c.get_document("flags") == {"newCheckout": True}
            assert c.as_dict() == {"greeting": "hello", "pool.size": "10", "newCheckout": "true"}

            seen = []
            threads = []

            @c.on_change("application")
            async def on_app(e: ConfigChangeEvent):
                await asyncio.sleep(0)
                threads.append(threading.current_thread())
                seen.append(("async", e.namespace))

            c.add_change_listener(lambda e: seen.append(("sync", e.namespace)))

            async def first_change():
                async for e in c.changes("application"):
                    return e

            waiter = asyncio.create_task(first_change())
            await wait_for(lambda: c.connected, "connected")
            await asyncio.to_thread(fake.publish, "application", {"greeting": "hello", "pool.size": "20"})
            e = await asyncio.wait_for(waiter, 5)
            assert e.changed_keys == ("pool.size",)
            await wait_for(lambda: len(seen) == 2, "listeners")
            assert seen == [("async", "application"), ("sync", "application")]
            assert threads == [loop_thread], "listeners run on the event loop"
            assert c.get_int("application", "pool.size") == 20
            await c.refresh()

            ended = asyncio.create_task(first_change())
            await asyncio.sleep(0.05)
        assert await asyncio.wait_for(ended, 5) is None, "changes() ends on close"

    asyncio.run(main())
