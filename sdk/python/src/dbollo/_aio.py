"""asyncio front end for :class:`~dbollo.DbolloClient`."""

from __future__ import annotations

import asyncio
import inspect
import logging
from typing import Any, AsyncIterator, Awaitable, Callable, Dict, List, Optional, Tuple, Union

from ._client import DbolloClient
from ._types import ConfigChangeEvent, ConfigSnapshot, DbolloOptions, Transport

log = logging.getLogger("dbollo")

AsyncChangeListener = Callable[[ConfigChangeEvent], Union[Awaitable[Any], Any]]


class AsyncDbolloClient:
    """The same client for asyncio applications.

    ::

        async with await AsyncDbolloClient.start(server=..., app="order-service", env="PRO") as client:
            port = client.get_int("application", "server.port", 8080)

            @client.on_change("application")
            async def reload(e):
                await pool.resize(client.get_int("application", "pool.size", 10))

            async for e in client.changes("feature-flags"):
                ...

    Reads never block, so getters are plain methods. Network I/O runs on the
    client's own background threads; listeners (sync or ``async def``) run on
    the event loop that called :meth:`start`.
    """

    def __init__(self, client: DbolloClient, loop: asyncio.AbstractEventLoop) -> None:
        self._c = client
        self._loop = loop
        self._queues: List[Tuple["asyncio.Queue[Optional[ConfigChangeEvent]]", frozenset]] = []
        self._listeners: List[Tuple[AsyncChangeListener, frozenset]] = []
        self._c.add_change_listener(self._on_event)

    @classmethod
    async def start(cls, options: Optional[DbolloOptions] = None, **kwargs: Any) -> "AsyncDbolloClient":
        """Loads every namespace without blocking the event loop and starts watching.

        :raises DbolloError: if a namespace can be loaded neither from the server nor from the cache
        """
        loop = asyncio.get_running_loop()
        client = await asyncio.to_thread(DbolloClient.start, options, **kwargs)
        return cls(client, loop)

    @property
    def sync_client(self) -> DbolloClient:
        """The underlying thread-based client."""
        return self._c

    # reads (in memory, never block)
    @property
    def options(self) -> DbolloOptions:
        return self._c.options

    @property
    def namespaces(self) -> Tuple[str, ...]:
        return self._c.namespaces

    def get(self, namespace: str, key: str, default: Optional[str] = None) -> Optional[str]:
        return self._c.get(namespace, key, default)

    def get_property(self, key: str, default: Optional[str] = None) -> Optional[str]:
        return self._c.get_property(key, default)

    def get_int(self, namespace: str, key: str, default: int = 0) -> int:
        return self._c.get_int(namespace, key, default)

    def get_float(self, namespace: str, key: str, default: float = 0.0) -> float:
        return self._c.get_float(namespace, key, default)

    def get_bool(self, namespace: str, key: str, default: bool = False) -> bool:
        return self._c.get_bool(namespace, key, default)

    def get_content(self, namespace: str) -> Optional[str]:
        return self._c.get_content(namespace)

    def get_document(self, namespace: str) -> Any:
        return self._c.get_document(namespace)

    def flatten(self, namespace: str) -> Dict[str, str]:
        return self._c.flatten(namespace)

    def as_dict(self) -> Dict[str, str]:
        return self._c.as_dict()

    def get_snapshot(self, namespace: str) -> Optional[ConfigSnapshot]:
        return self._c.get_snapshot(namespace)

    @property
    def connected(self) -> bool:
        return self._c.connected

    @property
    def transport(self) -> Optional[Transport]:
        return self._c.transport

    # listeners
    def add_change_listener(self, listener: AsyncChangeListener, *namespaces: str) -> AsyncChangeListener:
        """Registers a listener (plain function or ``async def``) that runs on the event loop.
        Listeners for one event run in registration order; async ones are awaited one by one."""
        if not callable(listener):
            raise TypeError("listener must be callable")
        self._listeners = self._listeners + [(listener, frozenset(namespaces))]
        return listener

    def on_change(self, *namespaces: str) -> Callable[[AsyncChangeListener], AsyncChangeListener]:
        def deco(fn: AsyncChangeListener) -> AsyncChangeListener:
            return self.add_change_listener(fn, *namespaces)
        return deco

    def remove_change_listener(self, listener: AsyncChangeListener) -> None:
        self._listeners = [r for r in self._listeners if r[0] is not listener]

    async def changes(self, *namespaces: str) -> AsyncIterator[ConfigChangeEvent]:
        """Async iterator over change events (of the given namespaces, or all).
        Ends when the client is closed."""
        q: "asyncio.Queue[Optional[ConfigChangeEvent]]" = asyncio.Queue()
        entry = (q, frozenset(namespaces))
        self._queues.append(entry)
        try:
            while True:
                ev = await q.get()
                if ev is None:
                    return
                yield ev
        finally:
            if entry in self._queues:
                self._queues.remove(entry)

    def _on_event(self, ev: ConfigChangeEvent) -> None:
        # Runs on the client's dispatcher thread.
        try:
            fut = asyncio.run_coroutine_threadsafe(self._deliver(ev), self._loop)
        except RuntimeError:  # loop closed
            return
        try:
            fut.result()
        except Exception:  # pragma: no cover - _deliver catches everything
            log.exception("dbollo: async dispatch failed")

    async def _deliver(self, ev: ConfigChangeEvent) -> None:
        for q, nss in list(self._queues):
            if not nss or ev.namespace in nss:
                q.put_nowait(ev)
        for listener, nss in list(self._listeners):
            if nss and ev.namespace not in nss:
                continue
            try:
                r = listener(ev)
                if inspect.isawaitable(r):
                    await r
            except Exception:
                log.exception("dbollo: change listener failed for %s", ev.namespace)

    # control
    async def refresh(self) -> None:
        """Re-fetches every namespace now (normally not needed)."""
        await asyncio.to_thread(self._c.refresh)

    async def close(self) -> None:
        """Stops watching; pending ``changes()`` iterators end. Values stay readable."""
        await asyncio.to_thread(self._c.close)
        for q, _ in list(self._queues):
            q.put_nowait(None)

    async def __aenter__(self) -> "AsyncDbolloClient":
        return self

    async def __aexit__(self, *exc: Any) -> None:
        await self.close()
