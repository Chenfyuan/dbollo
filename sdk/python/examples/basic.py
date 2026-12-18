"""Reads a few values and prints every change until Ctrl+C.

    DBOLLO_SERVER=http://127.0.0.1:8080 python examples/basic.py

Start the server with `dbollo -demo` to get the order-service sample app.
"""

import logging
import os
import signal
import threading

from dbollo import DbolloClient

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")

with DbolloClient.start(
    server=os.environ.get("DBOLLO_SERVER", "http://127.0.0.1:8080"),
    app=os.environ.get("DBOLLO_APP", "order-service"),
    env=os.environ.get("DBOLLO_ENV", "DEV"),
    namespaces=os.environ.get("DBOLLO_NAMESPACES", "application"),
    token=os.environ.get("DBOLLO_TOKEN"),
    cache_dir=os.path.expanduser("~/.dbollo/cache"),
) as client:
    for ns in client.namespaces:
        s = client.get_snapshot(ns)
        print(f"{ns} v{s.version} ({s.format}{', from cache' if s.from_cache else ''})")
        for k, v in client.flatten(ns).items():
            print(f"  {k} = {v}")

    @client.on_change()
    def show(e):
        for c in e.changes:
            print(f"{e.namespace}: {c.type.value} {c.key}: {c.old_value!r} -> {c.new_value!r}")

    print("watching for changes, Ctrl+C to stop")
    stop = threading.Event()
    signal.signal(signal.SIGINT, lambda *_: stop.set())
    stop.wait()
