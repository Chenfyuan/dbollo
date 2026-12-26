package io.github.chenfyuan.dbollo.client;

import io.github.chenfyuan.dbollo.client.internal.HttpStatusException;
import io.github.chenfyuan.dbollo.client.internal.Json;
import io.github.chenfyuan.dbollo.client.internal.LocalCache;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.lang.System.Logger.Level;
import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpHeaders;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.net.http.HttpTimeoutException;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.Executor;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ThreadLocalRandom;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.locks.ReentrantLock;

/**
 * Java client for the Dbollo configuration center.
 *
 * <pre>{@code
 * DbolloClient client = DbolloClient.start(DbolloOptions.builder()
 *         .server("http://dbollo.internal:8080")
 *         .app("order-service").env("PRO")
 *         .namespaces("application", "risk-rules")
 *         .token(System.getenv("DBOLLO_TOKEN"))
 *         .cacheDir(Path.of("/var/cache/dbollo"))
 *         .build());
 * int port = client.getInt("application", "server.port", 8080);
 * String rules = client.getContent("risk-rules");
 * client.addChangeListener(e -> log.info("{} -> v{}: {}", e.namespace(), e.version(), e.changes()));
 * }</pre>
 *
 * <p>{@link #start} loads every namespace before it returns. If the server
 * cannot be reached, a namespace is loaded from the local cache instead, and
 * the start fails only when there is no cache either. After that a
 * background thread keeps one Server-Sent Events stream open (falling back
 * to long polling when SSE cannot get through) and re-fetches a namespace as
 * soon as the server reports a new release for this instance, which includes
 * gray releases matched by IP, label or percentage.
 *
 * <p>The client is thread-safe. Close it to stop the background threads.
 */
public final class DbolloClient implements AutoCloseable {

    private static final System.Logger LOG = System.getLogger("io.github.chenfyuan.dbollo");

    /**
     * Set by the server when the app's client auth is in warn mode and the request had no valid token:
     * it was served, but will be refused once the app enforces client auth.
     */
    public static final String AUTH_WARNING_HEADER = "X-Dbollo-Auth-Warning";
    private static final Duration MIN_BACKOFF = Duration.ofSeconds(1);
    private static final int BROKEN_STREAMS_BEFORE_FALLBACK = 3;

    private record Registration(ConfigChangeListener listener, Set<String> namespaces) {
    }

    private final DbolloOptions opt;
    private final java.util.concurrent.atomic.AtomicBoolean authWarned = new java.util.concurrent.atomic.AtomicBoolean();
    private final HttpClient http;
    private final LocalCache cache;
    private final Map<String, ConfigSnapshot> snaps = new ConcurrentHashMap<>();
    private final Map<String, String> etags = new ConcurrentHashMap<>();
    private final List<Registration> listeners = new CopyOnWriteArrayList<>();
    private final Executor listenerExecutor;
    private final ExecutorService ownedListenerExecutor;
    private final ScheduledExecutorService scheduler;
    private final ReentrantLock refreshLock = new ReentrantLock();
    private final Object applyLock = new Object();
    private final Thread watchThread;

    private volatile boolean closed;
    private volatile boolean connected;
    private volatile Transport activeTransport;
    private volatile InputStream currentStream;
    private volatile long lastActivityNanos;

    private DbolloClient(DbolloOptions opt) {
        this.opt = opt;
        this.http = opt.httpClient() != null ? opt.httpClient()
                : HttpClient.newBuilder()
                        .version(HttpClient.Version.HTTP_1_1)
                        .connectTimeout(opt.connectTimeout())
                        .followRedirects(HttpClient.Redirect.NORMAL)
                        .build();
        this.cache = new LocalCache(opt.cacheDir(), opt.app(), opt.env(), opt.cluster());
        if (opt.listenerExecutor() != null) {
            this.listenerExecutor = opt.listenerExecutor();
            this.ownedListenerExecutor = null;
        } else {
            this.ownedListenerExecutor = Executors.newSingleThreadExecutor(daemon("dbollo-listener-" + opt.app()));
            this.listenerExecutor = ownedListenerExecutor;
        }
        this.scheduler = Executors.newSingleThreadScheduledExecutor(daemon("dbollo-scheduler-" + opt.app()));
        this.watchThread = daemon("dbollo-watch-" + opt.app()).newThread(this::watchLoop);
    }

    /**
     * Loads every namespace (from the server, or from the local cache when the
     * server is unreachable) and starts watching for changes.
     *
     * @throws DbolloException if a namespace can be loaded from neither
     */
    public static DbolloClient start(DbolloOptions options) {
        DbolloClient c = new DbolloClient(Objects.requireNonNull(options, "options"));
        try {
            c.loadAll();
        } catch (RuntimeException e) {
            c.close();
            throw e;
        }
        c.watchThread.start();
        long sec = Math.max(1, options.sseIdleTimeout().toSeconds() / 4);
        c.scheduler.scheduleWithFixedDelay(c::checkIdle, sec, Math.min(sec, 5), TimeUnit.SECONDS);
        if (!options.refreshInterval().isZero() && !options.refreshInterval().isNegative()) {
            long ms = options.refreshInterval().toMillis();
            c.scheduler.scheduleWithFixedDelay(c::refreshQuietly, ms, ms, TimeUnit.MILLISECONDS);
        }
        LOG.log(Level.INFO, "dbollo: started {0}", options);
        return c;
    }

    // ------------------------------------------------------------------ reading

    /** The options this client was started with. */
    public DbolloOptions options() {
        return opt;
    }

    /** Namespaces in priority order. */
    public List<String> namespaces() {
        return opt.namespaces();
    }

    /** A value from one namespace, or null when the key is missing. */
    public String getProperty(String namespace, String key) {
        ConfigSnapshot s = snaps.get(namespace);
        return s == null ? null : s.configurations().get(key);
    }

    public String getProperty(String namespace, String key, String defaultValue) {
        String v = getProperty(namespace, key);
        return v == null ? defaultValue : v;
    }

    /**
     * Looks a key up in every properties namespace, in the order they were
     * configured; the first one that has it wins.
     */
    public String getProperty(String key) {
        for (String ns : opt.namespaces()) {
            ConfigSnapshot s = snaps.get(ns);
            if (s != null && s.isProperties()) {
                String v = s.configurations().get(key);
                if (v != null) {
                    return v;
                }
            }
        }
        return null;
    }

    public String getPropertyOrDefault(String key, String defaultValue) {
        String v = getProperty(key);
        return v == null ? defaultValue : v;
    }

    public int getInt(String namespace, String key, int defaultValue) {
        String v = getProperty(namespace, key);
        if (v == null) {
            return defaultValue;
        }
        try {
            return Integer.parseInt(v.trim());
        } catch (NumberFormatException e) {
            LOG.log(Level.WARNING, "dbollo: {0}/{1}={2} is not an int, using {3}", namespace, key, v, defaultValue);
            return defaultValue;
        }
    }

    public long getLong(String namespace, String key, long defaultValue) {
        String v = getProperty(namespace, key);
        if (v == null) {
            return defaultValue;
        }
        try {
            return Long.parseLong(v.trim());
        } catch (NumberFormatException e) {
            LOG.log(Level.WARNING, "dbollo: {0}/{1}={2} is not a long, using {3}", namespace, key, v, defaultValue);
            return defaultValue;
        }
    }

    public double getDouble(String namespace, String key, double defaultValue) {
        String v = getProperty(namespace, key);
        if (v == null) {
            return defaultValue;
        }
        try {
            return Double.parseDouble(v.trim());
        } catch (NumberFormatException e) {
            LOG.log(Level.WARNING, "dbollo: {0}/{1}={2} is not a number, using {3}", namespace, key, v, defaultValue);
            return defaultValue;
        }
    }

    /** {@code true}/{@code false} (case-insensitive); anything else returns the default. */
    public boolean getBoolean(String namespace, String key, boolean defaultValue) {
        String v = getProperty(namespace, key);
        if (v == null) {
            return defaultValue;
        }
        String t = v.trim();
        if (t.equalsIgnoreCase("true")) {
            return true;
        }
        if (t.equalsIgnoreCase("false")) {
            return false;
        }
        LOG.log(Level.WARNING, "dbollo: {0}/{1}={2} is not a boolean, using {3}", namespace, key, v, defaultValue);
        return defaultValue;
    }

    /**
     * The original text of a namespace: the document body for json, yaml and
     * text namespaces, or the items rendered as a {@code .properties} file for
     * properties namespaces. Null when the namespace is unknown.
     */
    public String getContent(String namespace) {
        ConfigSnapshot s = snaps.get(namespace);
        if (s == null) {
            return null;
        }
        if (!s.isProperties()) {
            return s.content();
        }
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, String> e : s.configurations().entrySet()) {
            sb.append(escapeProperty(e.getKey(), true)).append(" = ").append(escapeProperty(e.getValue(), false)).append('\n');
        }
        return sb.toString();
    }

    /** A copy of everything known about a namespace. */
    public Optional<ConfigSnapshot> getSnapshot(String namespace) {
        return Optional.ofNullable(snaps.get(namespace));
    }

    /** Whether the change stream (or long polling) is currently working. */
    public boolean isConnected() {
        return connected;
    }

    /** The transport in use right now ({@link Transport#SSE} or {@link Transport#LONG_POLLING}). */
    public Transport currentTransport() {
        return activeTransport;
    }

    // ---------------------------------------------------------------- listeners

    /** Registers a listener for every namespace. */
    public void addChangeListener(ConfigChangeListener listener) {
        listeners.add(new Registration(Objects.requireNonNull(listener), Set.of()));
    }

    /** Registers a listener for some namespaces only. */
    public void addChangeListener(ConfigChangeListener listener, String... namespaces) {
        listeners.add(new Registration(Objects.requireNonNull(listener), Set.of(namespaces)));
    }

    public void removeChangeListener(ConfigChangeListener listener) {
        listeners.removeIf(r -> r.listener() == listener);
    }

    // ------------------------------------------------------------------ control

    /**
     * Re-fetches every namespace now and applies any change; normally not
     * needed because pushes arrive within milliseconds.
     *
     * @throws DbolloException if a namespace cannot be fetched
     */
    public void refresh() {
        List<String> failed = new ArrayList<>();
        for (String ns : opt.namespaces()) {
            try {
                refreshNamespace(ns);
            } catch (IOException e) {
                failed.add(ns + ": " + e.getMessage());
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new DbolloException("dbollo: refresh interrupted");
            }
        }
        if (!failed.isEmpty()) {
            throw new DbolloException("dbollo: refresh failed for " + failed);
        }
    }

    /** Stops the background threads. Values stay readable. */
    @Override
    public void close() {
        if (closed) {
            return;
        }
        closed = true;
        connected = false;
        closeStream();
        watchThread.interrupt();
        scheduler.shutdownNow();
        if (watchThread.isAlive() && Thread.currentThread() != watchThread) {
            try {
                watchThread.join(2000);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }
        if (ownedListenerExecutor != null) {
            ownedListenerExecutor.shutdown();
        }
    }

    // --------------------------------------------------------------- internals

    private void loadAll() {
        List<String> failures = new ArrayList<>();
        for (String ns : opt.namespaces()) {
            try {
                ConfigSnapshot s = fetch(ns, false);
                snaps.put(ns, s);
            } catch (IOException | RuntimeException e) {
                ConfigSnapshot cached = readCache(ns);
                if (cached == null) {
                    failures.add(ns + ": " + describe(e) + (cache.enabled() ? " (no local cache)" : " (cache disabled)"));
                    continue;
                }
                String what = e instanceof HttpStatusException hs && hs.status() == 401
                        ? "server refused the client token" : "server unavailable";
                LOG.log(Level.WARNING, "dbollo: {0} for {1}, using cached v{2}: {3}",
                        what, ns, cached.version(), describe(e));
                snaps.put(ns, cached);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new DbolloException("dbollo: interrupted while loading " + ns);
            }
        }
        if (!failures.isEmpty()) {
            throw new DbolloException("dbollo: cannot load " + opt.app() + "/" + opt.env() + "/" + opt.cluster()
                    + " " + String.join("; ", failures));
        }
    }

    private ConfigSnapshot readCache(String ns) {
        if (!cache.enabled()) {
            return null;
        }
        try {
            LocalCache.Entry e = cache.read(ns);
            return new ConfigSnapshot(ns, e.format(), e.releaseId(), e.version(), e.gray(), e.configurations(), List.of(), true);
        } catch (IOException | RuntimeException e) {
            return null;
        }
    }

    private static String describe(Throwable e) {
        String m = e.getMessage();
        return m == null ? e.getClass().getSimpleName() : m;
    }

    private void refreshQuietly() {
        for (String ns : opt.namespaces()) {
            if (closed) {
                return;
            }
            try {
                refreshNamespace(ns);
            } catch (IOException e) {
                LOG.log(Level.DEBUG, "dbollo: periodic refresh of {0} failed: {1}", ns, describe(e));
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return;
            } catch (RuntimeException e) {
                LOG.log(Level.WARNING, "dbollo: periodic refresh of " + ns + " failed", e);
            }
        }
    }

    /** Fetch and apply under one lock so an older response never overwrites a newer one. */
    private void refreshNamespace(String ns) throws IOException, InterruptedException {
        refreshNamespace(ns, 0);
    }

    /**
     * Fetches and applies a namespace. With {@code want} (the release a change
     * notification named), an answer that is still the release this client has
     * is not accepted: it came from a replica that has not heard of the release
     * yet, and {@link BehindException} is thrown instead.
     */
    private void refreshNamespace(String ns, long want) throws IOException, InterruptedException {
        refreshLock.lockInterruptibly();
        try {
            ConfigSnapshot s = fetch(ns, true);
            ConfigSnapshot cur0 = snaps.get(ns);
            if (want != 0 && cur0 != null && cur0.releaseId() != want
                    && (s == null || s.releaseId() == cur0.releaseId())) {
                throw new BehindException(ns, want);
            }
            if (s != null) {
                apply(s);
            } else {
                ConfigSnapshot cur = snaps.get(ns);
                if (cur != null && cur.fromCache()) {
                    snaps.put(ns, cur.withFromCache(false));
                }
            }
        } finally {
            refreshLock.unlock();
        }
    }

    /** Logs the server's warn-mode client auth warning, once per client. */
    private void authWarning(HttpResponse<?> resp) {
        resp.headers().firstValue(AUTH_WARNING_HEADER).ifPresent(w -> {
            if (authWarned.compareAndSet(false, true)) {
                LOG.log(Level.WARNING, "dbollo: app {0} served this client without a valid token ({1}). Set the token "
                        + "option (dbollo.token in Spring Boot) to a client token from the console (app settings > access tokens) "
                        + "before the app switches to enforce", opt.app(), w);
            }
        });
    }

    private HttpRequest.Builder request(URI uri) {
        HttpRequest.Builder b = HttpRequest.newBuilder(uri)
                .header("User-Agent", "dbollo-java/" + version())
                .GET();
        if (opt.token() != null) {
            b.header("Authorization", "Bearer " + opt.token());
        }
        return b;
    }

    private static String version() {
        String v = DbolloClient.class.getPackage().getImplementationVersion();
        return v == null ? "dev" : v;
    }

    private static String seg(String s) {
        return URLEncoder.encode(s, StandardCharsets.UTF_8).replace("+", "%20");
    }

    private static String q(String s) {
        return URLEncoder.encode(s, StandardCharsets.UTF_8);
    }

    private StringBuilder clientQuery() {
        StringBuilder sb = new StringBuilder("instance=").append(q(opt.instanceId()));
        if (opt.ip() != null) {
            sb.append("&ip=").append(q(opt.ip()));
        }
        if (!opt.labels().isEmpty()) {
            sb.append("&labels=").append(q(String.join(",", opt.labels())));
        }
        if (opt.tag() != null) {
            sb.append("&tag=").append(q(opt.tag()));
        }
        return sb;
    }

    private String watchQuery() {
        StringBuilder sb = clientQuery();
        sb.append("&app=").append(q(opt.app()))
                .append("&env=").append(q(opt.env()))
                .append("&cluster=").append(q(opt.cluster()));
        List<String> parts = new ArrayList<>();
        for (String ns : opt.namespaces()) {
            ConfigSnapshot s = snaps.get(ns);
            parts.add(ns + ":" + (s == null ? 0 : s.releaseId()));
        }
        sb.append("&ns=").append(q(String.join(",", parts)));
        return sb.toString();
    }

    /**
     * Fetches one namespace. With {@code conditional}, sends the last ETag and
     * returns null on 304. Writes the local cache on success.
     */
    ConfigSnapshot fetch(String ns, boolean conditional) throws IOException, InterruptedException {
        URI uri = URI.create(opt.server() + "/v1/configs/" + seg(opt.app()) + "/" + seg(opt.env()) + "/"
                + seg(opt.cluster()) + "/" + seg(ns) + "?" + clientQuery());
        HttpRequest.Builder rb = request(uri).timeout(opt.requestTimeout());
        String etag = etags.get(ns);
        if (conditional && etag != null) {
            rb.header("If-None-Match", etag);
        }
        HttpResponse<String> resp = http.send(rb.build(), HttpResponse.BodyHandlers.ofString(StandardCharsets.UTF_8));
        authWarning(resp);
        if (resp.statusCode() == 304) {
            return null;
        }
        if (resp.statusCode() != 200) {
            throw new HttpStatusException(resp.statusCode(), errorMessage(resp.body()));
        }
        Map<String, Object> m = Json.parseObject(resp.body());
        Map<String, String> cfg = new LinkedHashMap<>();
        if (m.get("configurations") instanceof Map<?, ?> cm) {
            for (Map.Entry<?, ?> e : cm.entrySet()) {
                cfg.put(String.valueOf(e.getKey()), e.getValue() == null ? "" : String.valueOf(e.getValue()));
            }
        }
        ConfigSnapshot s = new ConfigSnapshot(ns, str(m.get("format")), num(m.get("releaseId")), num(m.get("version")),
                Boolean.TRUE.equals(m.get("gray")), cfg, LocalCache.list(m.get("redacted")), false);
        resp.headers().firstValue("ETag").ifPresent(t -> etags.put(ns, t));
        if (!s.redacted().isEmpty()) {
            LOG.log(Level.WARNING, "dbollo: {0} withheld secret keys {1}; configure a client token to read them",
                    ns, s.redacted());
        }
        try {
            cache.write(new LocalCache.Entry(ns, s.format(), s.releaseId(), s.version(), s.gray(), s.configurations()));
        } catch (IOException e) {
            LOG.log(Level.WARNING, "dbollo: cannot write cache for {0}: {1}", ns, describe(e));
        }
        return s;
    }

    private static String errorMessage(String body) {
        if (body == null) {
            return "";
        }
        try {
            Object e = Json.parseObject(body).get("error");
            if (e != null) {
                return e.toString();
            }
        } catch (RuntimeException ignored) {
            // not JSON
        }
        String t = body.strip();
        return t.length() > 512 ? t.substring(0, 512) : t;
    }

    private static String str(Object o) {
        return o == null ? null : o.toString();
    }

    private static long num(Object o) {
        return o instanceof Number n ? n.longValue() : 0L;
    }

    private void apply(ConfigSnapshot s) {
        ConfigChangeEvent ev;
        synchronized (applyLock) {
            ConfigSnapshot old = snaps.get(s.namespace());
            snaps.put(s.namespace(), s);
            if (old != null && old.releaseId() == s.releaseId() && old.configurations().equals(s.configurations())) {
                return;
            }
            ev = new ConfigChangeEvent(s.namespace(), s.releaseId(), s.version(), s.gray(),
                    diff(old == null ? Map.of() : old.configurations(), s.configurations()));
        }
        LOG.log(Level.INFO, "dbollo: {0} updated to v{1} (release {2}{3}), {4} key(s) changed",
                s.namespace(), s.version(), s.releaseId(), s.gray() ? ", gray" : "", ev.changes().size());
        for (Registration r : listeners) {
            if (!r.namespaces().isEmpty() && !r.namespaces().contains(s.namespace())) {
                continue;
            }
            try {
                listenerExecutor.execute(() -> {
                    try {
                        r.listener().onChange(ev);
                    } catch (RuntimeException | Error e) {
                        LOG.log(Level.ERROR, "dbollo: change listener failed for " + ev.namespace(), e);
                    }
                });
            } catch (RuntimeException e) {
                LOG.log(Level.WARNING, "dbollo: cannot dispatch change event: {0}", describe(e));
            }
        }
    }

    static List<ConfigChange> diff(Map<String, String> a, Map<String, String> b) {
        Set<String> keys = new TreeSet<>(a.keySet());
        keys.addAll(b.keySet());
        List<ConfigChange> out = new ArrayList<>();
        for (String k : keys) {
            String ov = a.get(k);
            String nv = b.get(k);
            if (ov == null) {
                out.add(new ConfigChange(k, ChangeType.ADDED, null, nv));
            } else if (nv == null) {
                out.add(new ConfigChange(k, ChangeType.DELETED, ov, null));
            } else if (!ov.equals(nv)) {
                out.add(new ConfigChange(k, ChangeType.MODIFIED, ov, nv));
            }
        }
        return Collections.unmodifiableList(out);
    }

    // ------------------------------------------------------------------ watch

    /** Thrown when the event stream cannot be used at all, so long polling should take over. */
    private static final class SseUnusableException extends IOException {
        private static final long serialVersionUID = 1L;

        SseUnusableException(String message) {
            super(message);
        }
    }

    private void watchLoop() {
        Duration backoff = MIN_BACKOFF;
        long sseBlockedUntil = 0;
        int brokenStreams = 0;
        while (!closed) {
            Thread.interrupted(); // clear a stale interrupt left by the idle watchdog
            Transport mode = opt.transport();
            if (mode == Transport.AUTO) {
                mode = System.nanoTime() - sseBlockedUntil < 0 ? Transport.LONG_POLLING : Transport.SSE;
            }
            activeTransport = mode;
            try {
                if (mode == Transport.SSE) {
                    boolean received = watchSse();
                    connected = false;
                    if (!received) {
                        throw new IOException("event stream closed before any data arrived");
                    }
                    brokenStreams = 0;
                    backoff = MIN_BACKOFF;
                    LOG.log(Level.DEBUG, "dbollo: event stream ended; reconnecting");
                    sleep(jitter(MIN_BACKOFF));
                } else {
                    longPollOnce();
                    backoff = MIN_BACKOFF;
                }
            } catch (InterruptedException e) {
                connected = false;
                if (closed) {
                    return;
                }
            } catch (IOException | RuntimeException e) {
                connected = false;
                if (closed) {
                    return;
                }
                boolean unusable = e instanceof SseUnusableException;
                boolean broken = mode == Transport.SSE && (unusable || e instanceof HttpTimeoutException
                        || "event stream closed before any data arrived".equals(e.getMessage()));
                if (opt.transport() == Transport.AUTO && broken) {
                    if (unusable || ++brokenStreams >= BROKEN_STREAMS_BEFORE_FALLBACK) {
                        brokenStreams = 0;
                        sseBlockedUntil = System.nanoTime() + opt.sseRetryAfter().toNanos();
                        LOG.log(Level.WARNING, "dbollo: event stream unusable ({0}); using long polling for {1}",
                                describe(e), opt.sseRetryAfter());
                        continue;
                    }
                }
                Level lvl = e instanceof HttpStatusException hs && hs.status() == 401 ? Level.ERROR : Level.WARNING;
                LOG.log(lvl, "dbollo: {0} watch failed: {1}; retrying in {2}", mode, describe(e), backoff);
                try {
                    sleep(jitter(backoff));
                } catch (InterruptedException ie) {
                    if (closed) {
                        return;
                    }
                }
                backoff = backoff.multipliedBy(2);
                if (backoff.compareTo(opt.maxBackoff()) > 0) {
                    backoff = opt.maxBackoff();
                }
            }
        }
    }

    private static Duration jitter(Duration d) {
        long ms = d.toMillis();
        return Duration.ofMillis(ms + ThreadLocalRandom.current().nextLong(Math.max(1, ms / 5)));
    }

    private void sleep(Duration d) throws InterruptedException {
        if (!closed) {
            Thread.sleep(d.toMillis());
        }
    }

    /** Returns whether any data (including heartbeats) arrived before the stream ended. */
    private boolean watchSse() throws IOException, InterruptedException {
        URI uri = URI.create(opt.server() + "/v1/watch?" + watchQuery());
        HttpRequest req = request(uri).timeout(opt.requestTimeout())
                .header("Accept", "text/event-stream")
                .header("Cache-Control", "no-cache")
                .build();
        HttpResponse<InputStream> resp = http.send(req, HttpResponse.BodyHandlers.ofInputStream());
        authWarning(resp);
        InputStream in = resp.body();
        int st = resp.statusCode();
        if (st != 200) {
            String body;
            try (in) {
                body = new String(in.readNBytes(512), StandardCharsets.UTF_8);
            }
            if (st == 404 || st == 405 || st == 406 || st == 501) {
                throw new SseUnusableException("HTTP " + st);
            }
            throw new HttpStatusException(st, errorMessage(body));
        }
        String ct = contentType(resp.headers());
        if (!ct.startsWith("text/event-stream")) {
            in.close();
            throw new SseUnusableException("unexpected content type " + ct);
        }
        currentStream = in;
        lastActivityNanos = System.nanoTime();
        if (closed) {
            in.close();
            return true;
        }
        boolean any = false;
        try (BufferedReader r = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8))) {
            String event = null;
            StringBuilder data = new StringBuilder();
            String line;
            while ((line = r.readLine()) != null) {
                lastActivityNanos = System.nanoTime();
                if (!any) {
                    any = true;
                    connected = true;
                }
                if (line.isEmpty()) {
                    if ("change".equals(event) && data.length() > 0) {
                        handleNotifications(data.toString());
                    }
                    event = null;
                    data.setLength(0);
                    continue;
                }
                if (line.startsWith(":")) {
                    continue;
                }
                int i = line.indexOf(':');
                String field = i < 0 ? line : line.substring(0, i);
                String value = i < 0 ? "" : line.substring(i + 1);
                if (value.startsWith(" ")) {
                    value = value.substring(1);
                }
                if (field.equals("event")) {
                    event = value;
                } else if (field.equals("data")) {
                    if (data.length() > 0) {
                        data.append('\n');
                    }
                    data.append(value);
                }
            }
        } finally {
            currentStream = null;
        }
        return any;
    }

    private static String contentType(HttpHeaders h) {
        return h.firstValue("Content-Type").orElse("").toLowerCase(java.util.Locale.ROOT).trim();
    }

    private void longPollOnce() throws IOException, InterruptedException {
        long secs = Math.max(1, opt.longPollTimeout().toSeconds());
        URI uri = URI.create(opt.server() + "/v1/notifications?" + watchQuery() + "&timeout=" + secs);
        HttpRequest req = request(uri).timeout(opt.longPollTimeout().plusSeconds(15)).build();
        HttpResponse<String> resp = http.send(req, HttpResponse.BodyHandlers.ofString(StandardCharsets.UTF_8));
        authWarning(resp);
        if (resp.statusCode() == 304) {
            connected = true;
            return;
        }
        if (resp.statusCode() != 200) {
            throw new HttpStatusException(resp.statusCode(), errorMessage(resp.body()));
        }
        connected = true;
        handleNotifications(resp.body());
    }

    /**
     * Re-fetches the namespaces a notification names. A fetch that fails, or
     * that a replica not yet aware of the release answers with the release this
     * client already has, is retried twice after a short wait; then the error is
     * rethrown so the stream reconnects and the server, which then sees our
     * older release id again, re-sends the notification.
     */
    private void handleNotifications(String json) throws IOException, InterruptedException {
        Object v;
        try {
            v = Json.parse(json);
        } catch (IllegalArgumentException e) {
            LOG.log(Level.WARNING, "dbollo: ignoring malformed notification: {0}", describe(e));
            return;
        }
        if (!(v instanceof List<?> list)) {
            return;
        }
        Map<String, Long> wanted = new LinkedHashMap<>();
        for (Object o : list) {
            if (o instanceof Map<?, ?> m && m.get("namespace") != null) {
                String ns = m.get("namespace").toString();
                if (opt.namespaces().contains(ns)) {
                    wanted.put(ns, m.get("releaseId") instanceof Number n ? n.longValue() : 0L);
                }
            }
        }
        for (Map.Entry<String, Long> e : wanted.entrySet()) {
            for (int attempt = 1; ; attempt++) {
                try {
                    refreshNamespace(e.getKey(), e.getValue());
                    break;
                } catch (IOException | RuntimeException ex) {
                    if (closed || attempt >= REFETCH_TRIES) {
                        throw ex;
                    }
                    LOG.log(Level.DEBUG, "dbollo: refetch {0} failed (try {1} of {2}): {3}", e.getKey(), attempt,
                            REFETCH_TRIES, describe(ex));
                    sleep(jitter(REFETCH_WAIT.multipliedBy(1L << (attempt - 1))));
                }
            }
        }
    }

    /** Quick re-fetches after a change notification before reconnecting. */
    private static final int REFETCH_TRIES = 3;
    private static final Duration REFETCH_WAIT = Duration.ofMillis(200);

    /** A change notification named a release the server's answer does not have yet. */
    private static final class BehindException extends IOException {
        private static final long serialVersionUID = 1L;

        BehindException(String ns, long want) {
            super("dbollo: " + ns + ": the server answered with the release this client already has, not the notified release " + want);
        }
    }

    private void checkIdle() {
        try {
            InputStream in = currentStream;
            if (in != null && System.nanoTime() - lastActivityNanos > opt.sseIdleTimeout().toNanos()) {
                LOG.log(Level.WARNING, "dbollo: no data on the event stream for {0}; reconnecting", opt.sseIdleTimeout());
                closeStream();
                watchThread.interrupt();
            }
        } catch (RuntimeException e) {
            LOG.log(Level.DEBUG, "dbollo: idle check failed", e);
        }
    }

    private void closeStream() {
        InputStream in = currentStream;
        currentStream = null;
        if (in != null) {
            try {
                in.close();
            } catch (IOException ignored) {
                // closing anyway
            }
        }
    }

    private static java.util.concurrent.ThreadFactory daemon(String name) {
        return r -> {
            Thread t = new Thread(r, name);
            t.setDaemon(true);
            return t;
        };
    }

    private static String escapeProperty(String s, boolean key) {
        StringBuilder sb = new StringBuilder(s.length());
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '\\' -> sb.append("\\\\");
                case '\n' -> sb.append("\\n");
                case '\r' -> sb.append("\\r");
                case '\t' -> sb.append("\\t");
                case '=', ':', '#', '!' -> {
                    if (key) {
                        sb.append('\\');
                    }
                    sb.append(c);
                }
                case ' ' -> {
                    if (key || i == 0) {
                        sb.append('\\');
                    }
                    sb.append(c);
                }
                default -> sb.append(c);
            }
        }
        return sb.toString();
    }
}
