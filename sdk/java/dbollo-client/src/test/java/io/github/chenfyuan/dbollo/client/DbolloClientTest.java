package io.github.chenfyuan.dbollo.client;

import io.github.chenfyuan.dbollo.client.internal.Json;
import io.github.chenfyuan.dbollo.client.testing.Await;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

class DbolloClientTest {

    private static final Duration WAIT = Duration.ofSeconds(5);

    @TempDir
    Path cacheDir;

    FakeDbollo fake;
    final List<DbolloClient> clients = new ArrayList<>();

    @BeforeEach
    void setUp() throws Exception {
        fake = new FakeDbollo();
        fake.publish("application", Map.of("server.port", "8080", "greeting", "hello", "feature.on", "true"));
        fake.publish("shared", Map.of("greeting", "from-shared", "timeout.ms", "250"));
        fake.publish("rules", "yaml", Map.of("content", "limits:\n  qps: 100\n"));
    }

    @AfterEach
    void tearDown() {
        clients.forEach(DbolloClient::close);
        fake.close();
    }

    private DbolloOptions.Builder opts(String... namespaces) {
        return DbolloOptions.builder()
                .server(fake.url() + "/")
                .app("shop").env("DEV")
                .namespaces(namespaces)
                .instanceId("unit-1")
                .cacheDir(cacheDir)
                .maxBackoff(Duration.ofMillis(200));
    }

    private DbolloClient start(DbolloOptions.Builder b) {
        DbolloClient c = DbolloClient.start(b.build());
        clients.add(c);
        return c;
    }

    @Test
    void loadsNamespacesWithIdentityAndToken() {
        DbolloClient c = start(opts("application", "shared", "rules").token("dbk_test").labels("canary", "blue").ip("10.0.0.7"));

        assertEquals("hello", c.getProperty("application", "greeting"));
        assertEquals(8080, c.getInt("application", "server.port", 0));
        assertTrue(c.getBoolean("application", "feature.on", false));
        assertEquals(250L, c.getLong("shared", "timeout.ms", 0));
        assertEquals(7, c.getInt("application", "missing", 7));
        assertEquals(3, c.getInt("application", "greeting", 3), "non-numeric falls back to default");
        // first properties namespace wins; yaml namespaces are not searched
        assertEquals("hello", c.getProperty("greeting"));
        assertEquals("250", c.getProperty("timeout.ms"));
        assertEquals("limits:\n  qps: 100\n", c.getContent("rules"));
        assertEquals("yaml", c.getSnapshot("rules").orElseThrow().format());
        assertFalse(c.getSnapshot("application").orElseThrow().fromCache());

        FakeDbollo.Seen first = fake.requests.get(0);
        assertEquals("/v1/configs/shop/DEV/default/application", first.path());
        assertEquals("Bearer dbk_test", first.authorization());
        assertTrue(first.query().contains("instance=unit-1"), first.query());
        assertTrue(first.query().contains("labels=canary%2Cblue"), first.query());
        assertTrue(first.query().contains("ip=10.0.0.7"), first.query());
    }

    @Test
    void sseChangeUpdatesValuesAndNotifiesListeners() throws Exception {
        DbolloClient c = start(opts("application", "rules"));
        BlockingQueue<ConfigChangeEvent> all = new LinkedBlockingQueue<>();
        BlockingQueue<ConfigChangeEvent> rulesOnly = new LinkedBlockingQueue<>();
        c.addChangeListener(e -> {
            throw new IllegalStateException("a broken listener must not stop the others");
        });
        c.addChangeListener(all::add);
        c.addChangeListener(rulesOnly::add, "rules");
        Await.until(WAIT, c::isConnected, "stream connected");
        assertEquals(Transport.SSE, c.currentTransport());

        long id = fake.publish("application", Map.of("server.port", "9090", "greeting", "hello", "new.key", "x"));

        ConfigChangeEvent e = all.poll(5, TimeUnit.SECONDS);
        assertNotNull(e, "change event");
        assertEquals("application", e.namespace());
        assertEquals(id, e.releaseId());
        assertEquals(List.of(
                new ConfigChange("feature.on", ChangeType.DELETED, "true", null),
                new ConfigChange("new.key", ChangeType.ADDED, null, "x"),
                new ConfigChange("server.port", ChangeType.MODIFIED, "8080", "9090")), e.changes());
        assertTrue(e.isChanged("server.port"));
        assertFalse(e.isChanged("greeting"));
        assertEquals("9090", c.getProperty("application", "server.port"));
        assertNull(rulesOnly.poll(200, TimeUnit.MILLISECONDS), "namespace filter");

        fake.publish("rules", "yaml", Map.of("content", "limits:\n  qps: 200\n"));
        ConfigChangeEvent r = rulesOnly.poll(5, TimeUnit.SECONDS);
        assertNotNull(r);
        assertEquals(List.of(new ConfigChange("content", ChangeType.MODIFIED, "limits:\n  qps: 100\n", "limits:\n  qps: 200\n")),
                r.changes());
        assertEquals("limits:\n  qps: 200\n", c.getContent("rules"));
    }

    @Test
    void fallsBackToLongPollingWhenSseIsUnavailable() throws Exception {
        fake.sseEnabled = false;
        DbolloClient c = start(opts("application"));
        BlockingQueue<ConfigChangeEvent> events = new LinkedBlockingQueue<>();
        c.addChangeListener(events::add);
        Await.until(WAIT, () -> c.currentTransport() == Transport.LONG_POLLING && c.isConnected(), "long polling");

        fake.publish("application", Map.of("greeting", "polled"));

        ConfigChangeEvent e = events.poll(5, TimeUnit.SECONDS);
        assertNotNull(e);
        assertEquals("polled", c.getProperty("application", "greeting"));
        assertTrue(fake.requests.stream().anyMatch(s -> s.path().equals("/v1/notifications")
                && s.query().contains("timeout=")));
    }

    @Test
    void longPollingOnlyNeverOpensAStream() throws Exception {
        DbolloClient c = start(opts("application").transport(Transport.LONG_POLLING));
        BlockingQueue<ConfigChangeEvent> events = new LinkedBlockingQueue<>();
        c.addChangeListener(events::add);
        Await.until(WAIT, c::isConnected, "polling");
        fake.publish("application", Map.of("greeting", "lp"));
        assertNotNull(events.poll(5, TimeUnit.SECONDS));
        assertEquals(0, fake.watchCalls.get());
    }

    @org.junit.jupiter.params.ParameterizedTest
    @org.junit.jupiter.params.provider.ValueSource(ints = {1, 5})
    void fetchAnsweredByALaggingReplicaDoesNotStick(int stale) throws Exception {
        DbolloClient c = start(opts("application").transport(Transport.SSE).refreshInterval(Duration.ZERO));
        BlockingQueue<ConfigChangeEvent> events = new LinkedBlockingQueue<>();
        c.addChangeListener(events::add);
        Await.until(WAIT, () -> fake.openStreams() == 1, "stream open");
        fake.behind.set(stale);
        fake.publish("application", Map.of("greeting", "new"));
        assertNotNull(events.poll(10, TimeUnit.SECONDS), "change applied");
        assertEquals("new", c.getProperty("application", "greeting"));
    }

    @Test
    void reconnectsAndCatchesUpOnChangesMissedWhileDisconnected() throws Exception {
        DbolloClient c = start(opts("application"));
        BlockingQueue<ConfigChangeEvent> events = new LinkedBlockingQueue<>();
        c.addChangeListener(events::add);
        Await.until(WAIT, () -> fake.openStreams() == 1, "stream open");

        fake.sseEnabled = false; // reconnects fail with 404 for a moment...
        fake.dropStreams();
        fake.publish("application", Map.of("greeting", "missed"));
        // ...but AUTO mode moves to long polling, which still sees it
        ConfigChangeEvent e = events.poll(5, TimeUnit.SECONDS);
        assertNotNull(e, "change published while the stream was down");
        assertEquals("missed", c.getProperty("application", "greeting"));
    }

    @Test
    void streamResendsKnownReleaseIdsOnReconnect() throws Exception {
        DbolloClient c = start(opts("application").transport(Transport.SSE));
        BlockingQueue<ConfigChangeEvent> events = new LinkedBlockingQueue<>();
        c.addChangeListener(events::add);
        Await.until(WAIT, () -> fake.openStreams() == 1, "stream open");
        long known = c.getSnapshot("application").orElseThrow().releaseId();

        fake.dropStreams();
        Await.until(WAIT, () -> fake.watchCalls.get() >= 2, "reconnect");
        assertTrue(fake.requests.stream().filter(s -> s.path().equals("/v1/watch"))
                .allMatch(s -> s.query().contains("ns=application%3A" + known)));
        fake.publish("application", Map.of("greeting", "after-reconnect"));
        assertNotNull(events.poll(5, TimeUnit.SECONDS));
    }

    @Test
    void refreshUsesEtagsAndFiresNothingWhenUnchanged() throws Exception {
        DbolloClient c = start(opts("application").transport(Transport.LONG_POLLING));
        BlockingQueue<ConfigChangeEvent> events = new LinkedBlockingQueue<>();
        c.addChangeListener(events::add);
        c.refresh();
        c.refresh();
        assertEquals(2, fake.notModified.get());
        assertTrue(fake.requests.stream().anyMatch(s -> s.ifNoneMatch() != null));
        assertNull(events.poll(200, TimeUnit.MILLISECONDS));
    }

    @Test
    void startsFromLocalCacheWhenServerIsDown() throws Exception {
        try (DbolloClient first = DbolloClient.start(opts("application", "rules").build())) {
            assertEquals("hello", first.getProperty("application", "greeting"));
        }
        Path file = cacheDir.resolve("shop+DEV+default+application.json");
        assertTrue(Files.exists(file));
        Map<String, Object> onDisk = Json.parseObject(Files.readString(file));
        assertEquals("application", onDisk.get("namespace"));
        assertEquals("properties", onDisk.get("format"));
        assertTrue(onDisk.get("configurations") instanceof Map);

        String url = fake.url();
        fake.close();
        DbolloClient c = start(DbolloOptions.builder().server(url).app("shop").env("DEV")
                .namespaces("application", "rules").cacheDir(cacheDir).maxBackoff(Duration.ofMillis(200)));
        assertEquals("hello", c.getProperty("application", "greeting"));
        assertEquals("limits:\n  qps: 100\n", c.getContent("rules"));
        assertTrue(c.getSnapshot("application").orElseThrow().fromCache());
        assertFalse(c.isConnected());
    }

    @Test
    void readsCacheFilesWrittenByTheGoSdk() throws Exception {
        // exactly what server/sdk/dbollo writes (json.Marshal of Snapshot)
        Files.writeString(cacheDir.resolve("shop+DEV+default+legacy.json"),
                "{\"namespace\":\"legacy\",\"format\":\"properties\",\"releaseId\":42,\"version\":7,\"gray\":true,"
                        + "\"configurations\":{\"a\":\"1\",\"msg\":\"\\u4f60\\u597d\\n\\\"q\\\"\"}}",
                StandardCharsets.UTF_8);
        DbolloClient c = start(opts("legacy"));
        ConfigSnapshot s = c.getSnapshot("legacy").orElseThrow();
        assertTrue(s.fromCache());
        assertEquals(42, s.releaseId());
        assertEquals(7, s.version());
        assertTrue(s.gray());
        assertEquals("你好\n\"q\"", s.configurations().get("msg"));
    }

    @Test
    void failsWhenNeitherServerNorCacheHasTheNamespace() {
        DbolloException e = assertThrows(DbolloException.class, () -> start(opts("nope")));
        assertTrue(e.getMessage().contains("nope: HTTP 404: namespace not found (no local cache)"), e.getMessage());
    }

    @Test
    void reportsTheServersAuthError() {
        fake.forcedStatus = 401;
        fake.forcedBody = "{\"error\":\"该应用要求客户端携带有效的 access token\"}";
        DbolloException e = assertThrows(DbolloException.class, () -> start(opts("application").cacheDir(null)));
        assertTrue(e.getMessage().contains("HTTP 401: 该应用要求客户端携带有效的 access token"), e.getMessage());
        assertTrue(e.getMessage().contains("(cache disabled)"), e.getMessage());
    }

    @Test
    void rendersPropertiesNamespacesAsText() {
        fake.publish("weird", Map.of("a key", "v=1", "b", " lead"));
        DbolloClient c = start(opts("weird"));
        assertEquals("a\\ key = v=1\nb = \\ lead\n", c.getContent("weird"));
    }

    @Test
    void validatesOptions() {
        assertThrows(IllegalArgumentException.class, () -> DbolloOptions.builder().app("a").env("b").build());
        DbolloOptions o = DbolloOptions.builder().server("http://x/").app("a").env("b").build();
        assertEquals("http://x", o.server());
        assertEquals("default", o.cluster());
        assertEquals(List.of("application"), o.namespaces());
        assertFalse(o.instanceId().isBlank());
        assertFalse(o.toString().contains("dbk_"));
    }
}
