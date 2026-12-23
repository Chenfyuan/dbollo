package io.github.chenfyuan.dbollo.client;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import io.github.chenfyuan.dbollo.client.internal.Json;

import java.io.IOException;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

/** In-process stand-in for the Dbollo client API, for unit tests. */
final class FakeDbollo implements AutoCloseable {

    record Release(long id, long version, String format, Map<String, String> cfg) {
    }

    record Seen(String path, String query, String authorization, String ifNoneMatch) {
    }

    private final HttpServer srv;
    private final ExecutorService pool = Executors.newCachedThreadPool(r -> {
        Thread t = new Thread(r, "fake-dbollo");
        t.setDaemon(true);
        return t;
    });
    final Map<String, Release> releases = new ConcurrentHashMap<>();
    final List<Seen> requests = new CopyOnWriteArrayList<>();
    private final List<OutputStream> streams = new CopyOnWriteArrayList<>();
    private final AtomicLong ids = new AtomicLong(100);
    final AtomicInteger notModified = new AtomicInteger();
    final AtomicInteger watchCalls = new AtomicInteger();
    final AtomicInteger pollCalls = new AtomicInteger();
    volatile boolean sseEnabled = true;
    volatile int forcedStatus;
    volatile String forcedBody = "";
    /** Config fetches still to answer with the previous release, like a replica that has not heard of the new one. */
    final AtomicInteger behind = new AtomicInteger();
    private final Map<String, Release> previous = new java.util.concurrent.ConcurrentHashMap<>();
    private final Object pollMonitor = new Object();

    FakeDbollo() throws IOException {
        srv = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        srv.setExecutor(pool);
        srv.createContext("/v1/configs/", this::configs);
        srv.createContext("/v1/watch", this::watch);
        srv.createContext("/v1/notifications", this::notifications);
        srv.start();
    }

    String url() {
        return "http://127.0.0.1:" + srv.getAddress().getPort();
    }

    long publish(String ns, String format, Map<String, String> cfg) {
        long version = releases.containsKey(ns) ? releases.get(ns).version() + 1 : 1;
        if (releases.containsKey(ns)) {
            previous.put(ns, releases.get(ns));
        }
        Release r = new Release(ids.incrementAndGet(), version, format, new LinkedHashMap<>(cfg));
        releases.put(ns, r);
        String evt = "event: change\ndata: " + Json.write(List.of(note(ns, r))) + "\n\n";
        for (OutputStream o : streams) {
            try {
                o.write(evt.getBytes(StandardCharsets.UTF_8));
                o.flush();
            } catch (IOException e) {
                streams.remove(o);
            }
        }
        synchronized (pollMonitor) {
            pollMonitor.notifyAll();
        }
        return r.id();
    }

    long publish(String ns, Map<String, String> cfg) {
        return publish(ns, "properties", cfg);
    }

    /** Ends every open event stream. */
    void dropStreams() {
        for (OutputStream o : streams) {
            try {
                o.close();
            } catch (IOException ignored) {
                // gone
            }
        }
        streams.clear();
    }

    int openStreams() {
        return streams.size();
    }

    private static Map<String, Object> note(String ns, Release r) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("namespace", ns);
        m.put("releaseId", r.id());
        m.put("version", r.version());
        m.put("gray", false);
        return m;
    }

    private void record(HttpExchange ex) {
        requests.add(new Seen(ex.getRequestURI().getPath(), ex.getRequestURI().getRawQuery(),
                ex.getRequestHeaders().getFirst("Authorization"), ex.getRequestHeaders().getFirst("If-None-Match")));
    }

    private static void send(HttpExchange ex, int status, String body) throws IOException {
        byte[] b = body.getBytes(StandardCharsets.UTF_8);
        ex.getResponseHeaders().set("Content-Type", "application/json; charset=utf-8");
        ex.sendResponseHeaders(status, status == 304 ? -1 : b.length);
        if (status != 304) {
            try (OutputStream o = ex.getResponseBody()) {
                o.write(b);
            }
        }
        ex.close();
    }

    private boolean forced(HttpExchange ex) throws IOException {
        if (forcedStatus != 0) {
            send(ex, forcedStatus, forcedBody);
            return true;
        }
        return false;
    }

    private void configs(HttpExchange ex) throws IOException {
        record(ex);
        if (forced(ex)) {
            return;
        }
        String[] parts = ex.getRequestURI().getPath().split("/");
        String ns = URLDecoder.decode(parts[parts.length - 1], StandardCharsets.UTF_8);
        Release r = releases.get(ns);
        if (r == null) {
            send(ex, 404, "{\"error\":\"namespace not found\"}");
            return;
        }
        if (previous.containsKey(ns) && behind.getAndUpdate(n -> n > 0 ? n - 1 : 0) > 0) {
            r = previous.get(ns);
        }
        String etag = "\"" + r.id() + "\"";
        ex.getResponseHeaders().set("ETag", etag);
        if (etag.equals(ex.getRequestHeaders().getFirst("If-None-Match"))) {
            notModified.incrementAndGet();
            send(ex, 304, "");
            return;
        }
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("namespace", ns);
        m.put("format", r.format());
        m.put("releaseId", r.id());
        m.put("version", r.version());
        m.put("gray", false);
        m.put("configurations", r.cfg());
        send(ex, 200, Json.write(m));
    }

    private Map<String, Long> known(HttpExchange ex) {
        Map<String, Long> out = new LinkedHashMap<>();
        for (String kv : ex.getRequestURI().getRawQuery().split("&")) {
            if (kv.startsWith("ns=")) {
                for (String part : URLDecoder.decode(kv.substring(3), StandardCharsets.UTF_8).split(",")) {
                    String[] p = part.split(":");
                    out.put(p[0], Long.parseLong(p[1]));
                }
            }
        }
        return out;
    }

    private List<Map<String, Object>> changed(Map<String, Long> known) {
        List<Map<String, Object>> out = new ArrayList<>();
        known.forEach((ns, id) -> {
            Release r = releases.get(ns);
            if (r != null && r.id() != id) {
                out.add(note(ns, r));
            }
        });
        return out;
    }

    private void watch(HttpExchange ex) throws IOException {
        record(ex);
        watchCalls.incrementAndGet();
        if (forced(ex)) {
            return;
        }
        if (!sseEnabled) {
            send(ex, 404, "404 page not found");
            return;
        }
        ex.getResponseHeaders().set("Content-Type", "text/event-stream");
        ex.sendResponseHeaders(200, 0);
        OutputStream o = ex.getResponseBody();
        StringBuilder first = new StringBuilder("retry: 3000\n\n");
        List<Map<String, Object>> ch = changed(known(ex));
        if (!ch.isEmpty()) {
            first.append("event: change\ndata: ").append(Json.write(ch)).append("\n\n");
        }
        o.write(first.toString().getBytes(StandardCharsets.UTF_8));
        o.flush();
        streams.add(o);
    }

    private void notifications(HttpExchange ex) throws IOException {
        record(ex);
        pollCalls.incrementAndGet();
        if (forced(ex)) {
            return;
        }
        Map<String, Long> known = known(ex);
        long deadline = System.currentTimeMillis() + 1500;
        synchronized (pollMonitor) {
            while (true) {
                List<Map<String, Object>> ch = changed(known);
                if (!ch.isEmpty()) {
                    send(ex, 200, Json.write(ch));
                    return;
                }
                long left = deadline - System.currentTimeMillis();
                if (left <= 0) {
                    send(ex, 304, "");
                    return;
                }
                try {
                    pollMonitor.wait(left);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    return;
                }
            }
        }
    }

    @Override
    public void close() {
        dropStreams();
        srv.stop(0);
        pool.shutdownNow();
    }
}
