package io.github.chenfyuan.dbollo.client;

import java.lang.management.ManagementFactory;
import java.net.InetAddress;
import java.net.http.HttpClient;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.Executor;

/**
 * Settings for a {@link DbolloClient}. Create with {@link #builder()}.
 */
public final class DbolloOptions {

    private final String server;
    private final String app;
    private final String env;
    private final String cluster;
    private final List<String> namespaces;
    private final String token;
    private final String instanceId;
    private final String ip;
    private final List<String> labels;
    private final String tag;
    private final Path cacheDir;
    private final Transport transport;
    private final Duration connectTimeout;
    private final Duration requestTimeout;
    private final Duration longPollTimeout;
    private final Duration sseIdleTimeout;
    private final Duration refreshInterval;
    private final Duration maxBackoff;
    private final Duration sseRetryAfter;
    private final HttpClient httpClient;
    private final Executor listenerExecutor;

    private DbolloOptions(Builder b) {
        if (isBlank(b.server) || isBlank(b.app) || isBlank(b.env)) {
            throw new IllegalArgumentException("dbollo: server, app and env are required");
        }
        String s = b.server.trim();
        while (s.endsWith("/")) {
            s = s.substring(0, s.length() - 1);
        }
        this.server = s;
        this.app = b.app.trim();
        this.env = b.env.trim();
        this.cluster = isBlank(b.cluster) ? "default" : b.cluster.trim();
        List<String> ns = new ArrayList<>();
        for (String n : b.namespaces) {
            if (!isBlank(n) && !ns.contains(n.trim())) {
                ns.add(n.trim());
            }
        }
        this.namespaces = ns.isEmpty() ? List.of("application") : List.copyOf(ns);
        this.token = isBlank(b.token) ? null : b.token.trim();
        this.instanceId = isBlank(b.instanceId) ? defaultInstanceId() : b.instanceId.trim();
        this.ip = isBlank(b.ip) ? null : b.ip.trim();
        List<String> ls = new ArrayList<>();
        for (String l : b.labels) {
            if (!isBlank(l)) {
                ls.add(l.trim());
            }
        }
        this.labels = List.copyOf(ls);
        this.tag = isBlank(b.tag) ? null : b.tag.trim();
        this.cacheDir = b.cacheDir;
        this.transport = Objects.requireNonNull(b.transport, "transport");
        this.connectTimeout = positive(b.connectTimeout, "connectTimeout");
        this.requestTimeout = positive(b.requestTimeout, "requestTimeout");
        this.longPollTimeout = positive(b.longPollTimeout, "longPollTimeout");
        this.sseIdleTimeout = positive(b.sseIdleTimeout, "sseIdleTimeout");
        this.refreshInterval = b.refreshInterval == null ? Duration.ZERO : b.refreshInterval;
        this.maxBackoff = positive(b.maxBackoff, "maxBackoff");
        this.sseRetryAfter = positive(b.sseRetryAfter, "sseRetryAfter");
        this.httpClient = b.httpClient;
        this.listenerExecutor = b.listenerExecutor;
    }

    public static Builder builder() {
        return new Builder();
    }

    private static boolean isBlank(String s) {
        return s == null || s.isBlank();
    }

    private static Duration positive(Duration d, String name) {
        if (d == null || d.isNegative() || d.isZero()) {
            throw new IllegalArgumentException("dbollo: " + name + " must be positive");
        }
        return d;
    }

    static String defaultInstanceId() {
        String host;
        try {
            host = InetAddress.getLocalHost().getHostName();
        } catch (Exception e) {
            host = System.getenv().getOrDefault("HOSTNAME", "unknown");
        }
        long pid;
        try {
            pid = ProcessHandle.current().pid();
        } catch (UnsupportedOperationException e) {
            String n = ManagementFactory.getRuntimeMXBean().getName();
            return n.contains("@") ? host + "-" + n.substring(0, n.indexOf('@')) : host;
        }
        return host + "-" + pid;
    }

    public String server() { return server; }
    public String app() { return app; }
    public String env() { return env; }
    public String cluster() { return cluster; }
    public List<String> namespaces() { return namespaces; }
    public String token() { return token; }
    public String instanceId() { return instanceId; }
    public String ip() { return ip; }
    public List<String> labels() { return labels; }
    /** Release tag to follow, or null. */
    public String tag() { return tag; }
    public Path cacheDir() { return cacheDir; }
    public Transport transport() { return transport; }
    public Duration connectTimeout() { return connectTimeout; }
    public Duration requestTimeout() { return requestTimeout; }
    public Duration longPollTimeout() { return longPollTimeout; }
    public Duration sseIdleTimeout() { return sseIdleTimeout; }
    public Duration refreshInterval() { return refreshInterval; }
    public Duration maxBackoff() { return maxBackoff; }
    public Duration sseRetryAfter() { return sseRetryAfter; }
    public HttpClient httpClient() { return httpClient; }
    public Executor listenerExecutor() { return listenerExecutor; }

    @Override
    public String toString() {
        return "DbolloOptions{server=" + server + ", app=" + app + ", env=" + env + ", cluster=" + cluster
                + ", namespaces=" + namespaces + ", instanceId=" + instanceId + ", labels=" + labels + ", tag=" + tag
                + ", token=" + (token == null ? "none" : "***") + ", cacheDir=" + cacheDir
                + ", transport=" + transport + "}";
    }

    /** Builder for {@link DbolloOptions}. */
    public static final class Builder {
        private String server;
        private String app;
        private String env;
        private String cluster;
        private final List<String> namespaces = new ArrayList<>();
        private String token;
        private String instanceId;
        private String ip;
        private final List<String> labels = new ArrayList<>();
        private String tag;
        private Path cacheDir;
        private Transport transport = Transport.AUTO;
        private Duration connectTimeout = Duration.ofSeconds(5);
        private Duration requestTimeout = Duration.ofSeconds(10);
        private Duration longPollTimeout = Duration.ofSeconds(60);
        private Duration sseIdleTimeout = Duration.ofSeconds(70);
        private Duration refreshInterval = Duration.ofMinutes(5);
        private Duration maxBackoff = Duration.ofSeconds(30);
        private Duration sseRetryAfter = Duration.ofMinutes(5);
        private HttpClient httpClient;
        private Executor listenerExecutor;

        private Builder() {
        }

        /** Base URL of the Dbollo server, e.g. {@code http://dbollo.internal:8080}. Required. */
        public Builder server(String server) { this.server = server; return this; }
        /** Application id. Required. */
        public Builder app(String app) { this.app = app; return this; }
        /** Environment, e.g. {@code DEV} or {@code PRO}. Required. */
        public Builder env(String env) { this.env = env; return this; }
        /** Cluster; defaults to {@code default}. Unpublished clusters fall back to default on the server. */
        public Builder cluster(String cluster) { this.cluster = cluster; return this; }
        /** Namespaces to load, in priority order. Defaults to {@code application}. */
        public Builder namespaces(String... namespaces) { return namespaces(List.of(namespaces)); }
        public Builder namespaces(Collection<String> namespaces) {
            this.namespaces.clear();
            this.namespaces.addAll(namespaces);
            return this;
        }
        /** Client access token ({@code dbk_...}); needed for secret values or apps that require client auth. */
        public Builder token(String token) { this.token = token; return this; }
        /** Stable instance id used for percentage gray and the console's instance list. Defaults to {@code hostname-pid}. */
        public Builder instanceId(String instanceId) { this.instanceId = instanceId; return this; }
        /** IP reported for IP gray rules; defaults to the address the server sees. */
        public Builder ip(String ip) { this.ip = ip; return this; }
        /** Labels matched by label gray rules, e.g. {@code canary}. */
        public Builder labels(String... labels) { return labels(List.of(labels)); }
        public Builder labels(Collection<String> labels) {
            this.labels.clear();
            this.labels.addAll(labels);
            return this;
        }
        /**
         * Follow a release tag (e.g. {@code stable}) in every namespace that has it;
         * namespaces without the tag serve their normal release.
         */
        public Builder tag(String tag) { this.tag = tag; return this; }
        /** Directory for last known configs; the client starts from it when the server is down. Null disables. */
        public Builder cacheDir(Path cacheDir) { this.cacheDir = cacheDir; return this; }
        public Builder transport(Transport transport) { this.transport = transport; return this; }
        public Builder connectTimeout(Duration d) { this.connectTimeout = d; return this; }
        /** Timeout of one config fetch. Default 10s. */
        public Builder requestTimeout(Duration d) { this.requestTimeout = d; return this; }
        /** How long one long poll waits on the server (the server caps it at 60s). */
        public Builder longPollTimeout(Duration d) { this.longPollTimeout = d; return this; }
        /** Reconnect when the event stream has been silent this long; the server sends a heartbeat every 20s. */
        public Builder sseIdleTimeout(Duration d) { this.sseIdleTimeout = d; return this; }
        /** Safety-net re-fetch of every namespace (uses ETag, so unchanged ones cost a 304). Zero disables. Default 5 min. */
        public Builder refreshInterval(Duration d) { this.refreshInterval = d; return this; }
        /** Upper bound of the reconnect backoff. Default 30s. */
        public Builder maxBackoff(Duration d) { this.maxBackoff = d; return this; }
        /** In {@link Transport#AUTO}, how long to stay on long polling before trying SSE again. Default 5 min. */
        public Builder sseRetryAfter(Duration d) { this.sseRetryAfter = d; return this; }
        /** Custom JDK HttpClient (proxy, TLS...). */
        public Builder httpClient(HttpClient httpClient) { this.httpClient = httpClient; return this; }
        /** Executor for change listeners; it should run tasks one at a time to keep event order. */
        public Builder listenerExecutor(Executor executor) { this.listenerExecutor = executor; return this; }

        public DbolloOptions build() {
            return new DbolloOptions(this);
        }
    }
}
