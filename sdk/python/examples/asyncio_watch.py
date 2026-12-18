"""asyncio version: an async listener plus an `async for` over changes.

    DBOLLO_SERVER=http://127.0.0.1:8080 python examples/asyncio_watch.py
"""

import asyncio
import os

from dbollo import AsyncDbolloClient


async def main() -> None:
    async with await AsyncDbolloClient.start(
        server=os.environ.get("DBOLLO_SERVER", "http://127.0.0.1:8080"),
        app=os.environ.get("DBOLLO_APP", "order-service"),
        env=os.environ.get("DBOLLO_ENV", "DEV"),
        namespaces=["application"],
    ) as client:
        print("timeout =", client.get("application", "order.timeout", "3s"))

        @client.on_change("application")
        async def reload_pool(e):
            if e.is_changed("pool.size"):
                await asyncio.sleep(0)  # e.g. resize a connection pool here
                print("pool.size ->", e.get_change("pool.size").new_value)

        async for e in client.changes():
            print(e.namespace, "changed:", ", ".join(e.changed_keys))


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        pass
