package io.github.chenfyuan.dbollo.client;

import io.github.chenfyuan.dbollo.client.testing.Await;
import io.github.chenfyuan.dbollo.client.testing.DbolloTestServer;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Runs the client against a real Dbollo server binary. */
class DbolloClientIT {

    private static final Duration WAIT = Duration.ofSeconds(10);

    @TempDir
    static Path dataDir;

    static DbolloTestServer server;

    @BeforeAll
    static void startServer() throws Exception {
        server = DbolloTestServer.start(dataDir.resolve("server"));
        // "shop" lets tokenless clients in (they get everything but secrets);
        // new apps enforce client auth by default, see the client auth tests
        server.createApp("shop", "off");
        server.setItem("shop", "DEV", "application", "greeting", "hello");
        server.setItem("shop", "DEV", "application", "pool.size", "8");
        server.setSecret("shop", "DEV", "application", "db.password", "s3cret");
        server.publish("shop", "DEV", "application");
        server.createNamespace("shop", "rules", "yaml");
        server.setText("shop", "DEV", "rules", "limits:\n  qps: 100\n");
        server.publish("shop", "DEV", "rules");
        server.createNamespace("shop", "flags", "json");
        server.setText("shop", "DEV", "flags", "{\"newCheckout\": true}");
        server.publish("shop", "DEV", "flags");
    }

    @AfterAll
    static void stopServer() {
        if (server != null) {
            server.close();
        }
    }

    private static DbolloOptions.Builder opts(Path cache) {
        return DbolloOptions.builder()
                .server(server.url()).app("shop").env("DEV")
                .namespaces("application", "rules", "flags")
                .cacheDir(cache)
                .maxBackoff(Duration.ofMillis(500));
    }

    @Test
    void grayReleaseByLabelReachesOnlyMatchingInstances() throws Exception {
        String token = server.createClientToken("shop");
        try (DbolloClient canary = DbolloClient.start(opts(dataDir.resolve("c1")).token(token).labels("canary").instanceId("canary-1").build());
             DbolloClient stable = DbolloClient.start(opts(dataDir.resolve("c2")).instanceId("stable-1").build())) {

            assertEquals("hello", canary.getProperty("application", "greeting"));
            assertEquals("s3cret", canary.getProperty("application", "db.password"), "token unlocks secrets");
            assertNull(stable.getProperty("application", "db.password"), "no token, secret withheld");
            assertEquals(List.of("db.password"), stable.getSnapshot("application").orElseThrow().redacted());
            assertEquals("limits:\n  qps: 100\n", canary.getContent("rules"));
            assertEquals("{\"newCheckout\": true}", canary.getContent("flags"));

            BlockingQueue<ConfigChangeEvent> canaryEvents = new LinkedBlockingQueue<>();
            BlockingQueue<ConfigChangeEvent> stableEvents = new LinkedBlockingQueue<>();
            canary.addChangeListener(canaryEvents::add);
            stable.addChangeListener(stableEvents::add);
            Await.until(WAIT, () -> canary.isConnected() && stable.isConnected(), "both connected");
            assertEquals(Transport.SSE, canary.currentTransport());

            server.setItem("shop", "DEV", "application", "greeting", "hi");
            long start = System.nanoTime();
            server.publishGrayToLabels("shop", "DEV", "application", "canary");

            ConfigChangeEvent e = canaryEvents.poll(10, TimeUnit.SECONDS);
            assertNotNull(e, "canary got the gray release");
            long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
            System.out.println("[it] gray publish -> canary callback: " + ms + " ms");
            assertTrue(e.gray());
            assertEquals(List.of(new ConfigChange("greeting", ChangeType.MODIFIED, "hello", "hi")), e.changes());
            assertEquals("hi", canary.getProperty("application", "greeting"));
            assertNull(stableEvents.poll(500, TimeUnit.MILLISECONDS), "stable instance is outside the gray rule");
            assertEquals("hello", stable.getProperty("application", "greeting"));

            server.promoteGray("shop", "DEV", "application");
            ConfigChangeEvent promoted = stableEvents.poll(10, TimeUnit.SECONDS);
            assertNotNull(promoted, "promotion reaches everyone");
            assertEquals("hi", stable.getProperty("application", "greeting"));
            assertFalse(promoted.gray());
            ConfigChangeEvent canaryPromoted = canaryEvents.poll(10, TimeUnit.SECONDS);
            assertNotNull(canaryPromoted, "canary moves from the gray release to the main one");
            assertTrue(canaryPromoted.changes().isEmpty(), "same values, new release");

            server.setText("shop", "DEV", "rules", "limits:\n  qps: 300\n");
            server.publish("shop", "DEV", "rules");
            Await.until(WAIT, () -> "limits:\n  qps: 300\n".equals(stable.getContent("rules")), "yaml update");
        }
    }

    @Test
    void longPollingWorksAgainstTheRealServer() throws Exception {
        try (DbolloClient c = DbolloClient.start(opts(null).namespaces("application")
                .transport(Transport.LONG_POLLING).longPollTimeout(Duration.ofSeconds(2)).build())) {
            BlockingQueue<ConfigChangeEvent> events = new LinkedBlockingQueue<>();
            c.addChangeListener(events::add);
            Await.until(WAIT, c::isConnected, "polling");
            Thread.sleep(300);
            server.setItem("shop", "DEV", "application", "pool.size", "16");
            server.publish("shop", "DEV", "application");
            ConfigChangeEvent e = events.poll(10, TimeUnit.SECONDS);
            assertNotNull(e);
            assertEquals(16, c.getInt("application", "pool.size", 0));
            assertTrue(e.isChanged("pool.size"));
        }
    }

    @Test
    void newAppsRequireAClientTokenByDefault() throws Exception {
        server.createApp("locked"); // the server's default: enforce
        server.setItem("locked", "DEV", "application", "k", "v");
        server.setSecret("locked", "DEV", "application", "pw", "s3cret");
        server.publish("locked", "DEV", "application");
        DbolloException e = assertThrows(DbolloException.class, () -> DbolloClient.start(DbolloOptions.builder()
                .server(server.url()).app("locked").env("DEV").build()));
        assertTrue(e.getMessage().contains("HTTP 401") && e.getMessage().contains("访问令牌"), e.getMessage());

        String token = server.createClientToken("locked");
        for (Transport t : new Transport[] {Transport.SSE, Transport.LONG_POLLING}) {
            try (DbolloClient c = DbolloClient.start(DbolloOptions.builder().server(server.url()).app("locked").env("DEV")
                    .token(token).transport(t).longPollTimeout(Duration.ofSeconds(1)).build())) {
                assertEquals("s3cret", c.getProperty("application", "pw"));
                Await.until(WAIT, c::isConnected, t + " connected with a token");
                server.setItem("locked", "DEV", "application", "k", "v-" + t);
                server.publish("locked", "DEV", "application");
                Await.until(WAIT, () -> ("v-" + t).equals(c.getProperty("application", "k")), t + " push");
            }
        }
    }

    @Test
    void warnModeServesTokenlessClientsAndLogsOnce() throws Exception {
        server.createApp("watched", "warn");
        server.setItem("watched", "DEV", "application", "k", "v");
        server.publish("watched", "DEV", "application");
        java.util.logging.Logger jul = java.util.logging.Logger.getLogger("io.github.chenfyuan.dbollo");
        List<String> warnings = new java.util.concurrent.CopyOnWriteArrayList<>();
        java.util.logging.Handler h = new java.util.logging.Handler() {
            @Override public void publish(java.util.logging.LogRecord r) {
                String m = java.text.MessageFormat.format(r.getMessage(), r.getParameters() == null ? new Object[0] : r.getParameters());
                if (m.contains("without a valid token")) warnings.add(m);
            }
            @Override public void flush() {}
            @Override public void close() {}
        };
        jul.addHandler(h);
        try (DbolloClient c = DbolloClient.start(DbolloOptions.builder().server(server.url()).app("watched").env("DEV").build())) {
            assertEquals("v", c.getProperty("application", "k"));
            Await.until(WAIT, c::isConnected, "connected");
            c.refresh();
        } finally {
            jul.removeHandler(h);
        }
        assertEquals(1, warnings.size(), warnings.toString());
        server.setClientAuth("watched", "enforce");
        DbolloException e = assertThrows(DbolloException.class, () -> DbolloClient.start(DbolloOptions.builder()
                .server(server.url()).app("watched").env("DEV").build()));
        assertTrue(e.getMessage().contains("HTTP 401"), e.getMessage());
    }

    @Test
    void survivesServerOutageStartsFromCacheAndResyncs() throws Exception {
        Path cache = dataDir.resolve("outage-cache");
        try (DbolloClient running = DbolloClient.start(opts(cache).build())) {
            BlockingQueue<ConfigChangeEvent> events = new LinkedBlockingQueue<>();
            running.addChangeListener(events::add);
            Await.until(WAIT, running::isConnected, "connected");
            String before = running.getProperty("application", "greeting");

            server.stop();
            Await.until(WAIT, () -> !running.isConnected(), "noticed the outage");
            assertEquals(before, running.getProperty("application", "greeting"), "values stay readable");

            // a fresh application instance starts while the server is down
            try (DbolloClient cold = DbolloClient.start(opts(cache).build())) {
                assertTrue(cold.getSnapshot("application").orElseThrow().fromCache());
                assertEquals(before, cold.getProperty("application", "greeting"));
                assertEquals("{\"newCheckout\": true}", cold.getContent("flags"));
            }

            server.restart();
            Await.until(Duration.ofSeconds(15), running::isConnected, "reconnected after restart");
            server.setItem("shop", "DEV", "application", "greeting", "back");
            server.publish("shop", "DEV", "application");
            Await.until(WAIT, () -> "back".equals(running.getProperty("application", "greeting")), "update after restart");
            assertNotNull(events.poll(5, TimeUnit.SECONDS));
        } finally {
            if (!server.isRunning()) {
                server.restart();
            }
        }
    }
}
