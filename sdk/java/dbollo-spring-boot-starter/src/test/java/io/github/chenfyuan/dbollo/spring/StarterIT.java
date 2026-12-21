package io.github.chenfyuan.dbollo.spring;

import io.github.chenfyuan.dbollo.client.DbolloClient;
import io.github.chenfyuan.dbollo.client.DbolloException;
import io.github.chenfyuan.dbollo.client.testing.Await;
import io.github.chenfyuan.dbollo.client.testing.DbolloTestServer;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.boot.WebApplicationType;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.boot.builder.SpringApplicationBuilder;
import org.springframework.boot.context.properties.ConfigurationProperties;
import org.springframework.boot.context.properties.EnableConfigurationProperties;
import org.springframework.context.ConfigurableApplicationContext;
import org.springframework.context.event.EventListener;
import org.springframework.core.env.Environment;
import org.springframework.stereotype.Component;

import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Boots real Spring applications against a real Dbollo server binary. */
class StarterIT {

    private static final Duration WAIT = Duration.ofSeconds(10);

    @TempDir
    static Path tmp;

    static DbolloTestServer server;
    static String token;

    @BeforeAll
    static void startServer() throws Exception {
        server = DbolloTestServer.start(tmp.resolve("server"));
        server.createApp("orders"); // the server's default: clients need a token
        token = server.createClientToken("orders");
        server.setItem("orders", "DEV", "application", "greeting", "hello from dbollo");
        server.setItem("orders", "DEV", "application", "pool.size", "8");
        server.setItem("orders", "DEV", "application", "orders.timeout", "5s");
        server.setItem("orders", "DEV", "application", "orders.tags[0]", "a");
        server.publish("orders", "DEV", "application");
        server.createNamespace("orders", "rules", "yaml");
        server.setText("orders", "DEV", "rules", "limits:\n  qps: 100\n  burst: 10\ngreeting: shadowed by application\n");
        server.publish("orders", "DEV", "rules");
        server.createNamespace("orders", "flags", "json");
        server.setText("orders", "DEV", "flags", "{\"feature\": {\"newCheckout\": true}, \"regions\": [\"sg\", \"hk\"]}");
        server.publish("orders", "DEV", "flags");
    }

    @AfterAll
    static void stopServer() {
        if (server != null) {
            server.close();
        }
    }

    private static SpringApplicationBuilder app(Path cache, String... extra) {
        List<String> props = new ArrayList<>(List.of(
                "spring.application.name=orders",
                "dbollo.server=" + server.url(),
                "dbollo.env=DEV",
                "dbollo.token=" + token,
                "dbollo.namespaces=application,rules,flags",
                "dbollo.cache-dir=" + cache,
                "dbollo.max-backoff=500ms"));
        props.addAll(List.of(extra));
        return new SpringApplicationBuilder(TestApp.class, ValueBean.class, Events.class).web(WebApplicationType.NONE)
                .properties(props.toArray(String[]::new));
    }

    @Test
    void valuesAreInjectedAndHotUpdated() throws Exception {
        try (ConfigurableApplicationContext ctx = app(tmp.resolve("c1")).run()) {
            Environment env = ctx.getEnvironment();
            ValueBean values = ctx.getBean(ValueBean.class);
            OrderProps props = ctx.getBean(OrderProps.class);
            Events events = ctx.getBean(Events.class);
            DbolloClient client = ctx.getBean(DbolloClient.class);

            assertSame(client, ((DbolloPropertySource) ctx.getEnvironment().getPropertySources()
                    .get(DbolloPropertySource.NAME)).getSource());
            assertEquals("hello from dbollo", env.getProperty("greeting"), "dbollo beats application.properties, and application beats rules");
            assertEquals("yes", env.getProperty("local.only"), "local keys still visible");
            assertEquals("100", env.getProperty("limits.qps"), "YAML namespace flattened");
            assertEquals("true", env.getProperty("feature.newCheckout"), "JSON namespace flattened");
            assertEquals("hk", env.getProperty("regions[1]"));
            assertEquals("hello from dbollo", values.greeting);
            assertEquals("HELLO FROM DBOLLO", values.shout);
            assertEquals(100, values.qps);
            assertEquals(8, values.poolSize);
            assertEquals(Duration.ofSeconds(5), props.getTimeout());
            assertEquals(List.of("a"), props.getTags());
            assertNull(props.getRegion());

            server.setItem("orders", "DEV", "application", "greeting", "hi");
            server.setItem("orders", "DEV", "application", "pool.size", "32");
            server.setItem("orders", "DEV", "application", "orders.timeout", "9s");
            server.setItem("orders", "DEV", "application", "orders.region", "sg");
            server.setItem("orders", "DEV", "application", "orders.tags[1]", "b");
            server.publish("orders", "DEV", "application");

            Await.until(WAIT, () -> "hi".equals(values.greeting) && "HI".equals(values.shout) && values.poolSize == 32,
                    "@Value fields updated");
            assertEquals("HI", values.shout, "SpEL re-evaluated");
            assertEquals(32, values.poolSize, "@Value setter updated");
            // @Value is re-injected before @ConfigurationProperties are re-bound, so wait for the re-bind too
            Await.until(WAIT, () -> Duration.ofSeconds(9).equals(props.getTimeout()) && "sg".equals(props.getRegion())
                    && List.of("a", "b").equals(props.getTags()), "@ConfigurationProperties re-bound");
            assertEquals("sg", props.getRegion(), "newly added key is bound");
            assertEquals(List.of("a", "b"), props.getTags());
            Await.until(WAIT, () -> !events.received.isEmpty(), "change event");
            DbolloConfigChangedEvent e = events.received.get(0);
            assertEquals("application", e.getNamespace());
            assertTrue(e.isChanged("greeting") && e.isChanged("orders.region"), e.getChangedPropertyKeys().toString());

            events.received.clear();
            server.setText("orders", "DEV", "rules", "limits:\n  qps: 300\n");
            server.publish("orders", "DEV", "rules");
            Await.until(WAIT, () -> values.qps == 300, "YAML change reached @Value");
            assertNull(env.getProperty("limits.burst"), "removed YAML key is gone");
            Await.until(WAIT, () -> !events.received.isEmpty(), "rules event");
            assertEquals(java.util.Set.of("limits.qps", "limits.burst"), events.received.get(0).getChangedPropertyKeys(),
                    "shadowed 'greeting' removal does not count, application still defines it");
        }
    }

    @Test
    void startsFromLocalCacheWhenServerIsDown() throws Exception {
        Path cache = tmp.resolve("c2");
        try (ConfigurableApplicationContext ctx = app(cache).run()) {
            assertFalse(ctx.getBean(DbolloClient.class).getSnapshot("application").orElseThrow().fromCache());
        }
        server.stop();
        try {
            try (ConfigurableApplicationContext ctx = app(cache).run()) {
                DbolloClient client = ctx.getBean(DbolloClient.class);
                assertTrue(client.getSnapshot("application").orElseThrow().fromCache());
                assertEquals(ctx.getEnvironment().getProperty("limits.qps"),
                        String.valueOf(ctx.getBean(ValueBean.class).qps));
                assertTrue(ctx.getEnvironment().containsProperty("feature.newCheckout"));
            }
            DbolloException e = assertThrows(DbolloException.class, () -> app(tmp.resolve("empty-cache")).run());
            assertTrue(e.getMessage().contains("no local cache"), e.getMessage());
            try (ConfigurableApplicationContext ctx = app(tmp.resolve("empty-cache"), "dbollo.fail-fast=false").run()) {
                assertEquals("from-local-file", ctx.getEnvironment().getProperty("greeting"));
                assertTrue(ctx.getBeansOfType(DbolloClient.class).isEmpty());
            }
        } finally {
            server.restart();
        }
    }

    @Test
    void doesNothingWithoutServerAddress() {
        try (ConfigurableApplicationContext ctx = new SpringApplicationBuilder(TestApp.class, ValueBean.class, Events.class)
                .web(WebApplicationType.NONE).properties("spring.application.name=orders").run()) {
            assertTrue(ctx.getBeansOfType(DbolloClient.class).isEmpty());
            assertNull(ctx.getEnvironment().getPropertySources().get(DbolloPropertySource.NAME));
            assertEquals("from-local-file", ctx.getBean(ValueBean.class).greeting);
        }
    }

    /** Nested classes of a test are not picked up by component scanning, so the beans are listed explicitly. */
    @SpringBootApplication
    @EnableConfigurationProperties(OrderProps.class)
    static class TestApp {
    }

    @Component
    static class ValueBean {
        @Value("${greeting}")
        String greeting;
        @Value("#{'${greeting}'.toUpperCase()}")
        String shout;
        @Value("${limits.qps:1}")
        int qps;
        int poolSize;

        @Value("${pool.size:1}")
        void setPoolSize(int poolSize) {
            this.poolSize = poolSize;
        }
    }

    @Component
    static class Events {
        final List<DbolloConfigChangedEvent> received = new CopyOnWriteArrayList<>();

        @EventListener
        void on(DbolloConfigChangedEvent e) {
            received.add(e);
        }
    }

    @ConfigurationProperties("orders")
    static class OrderProps {
        private Duration timeout = Duration.ofSeconds(1);
        private String region;
        private List<String> tags = new ArrayList<>();

        public Duration getTimeout() { return timeout; }
        public void setTimeout(Duration timeout) { this.timeout = timeout; }
        public String getRegion() { return region; }
        public void setRegion(String region) { this.region = region; }
        public List<String> getTags() { return tags; }
        public void setTags(List<String> tags) { this.tags = tags; }
    }
}
