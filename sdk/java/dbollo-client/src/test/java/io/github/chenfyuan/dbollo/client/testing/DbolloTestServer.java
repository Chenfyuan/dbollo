package io.github.chenfyuan.dbollo.client.testing;

import io.github.chenfyuan.dbollo.client.internal.Json;
import org.junit.jupiter.api.Assertions;
import org.junit.jupiter.api.Assumptions;

import java.io.IOException;
import java.net.CookieManager;
import java.net.ServerSocket;
import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * Runs a real Dbollo server binary for integration tests and drives it
 * through its management API. The binary comes from the system property
 * {@code dbollo.server.binary} (or the {@code DBOLLO_SERVER_BINARY}
 * environment variable); tests are skipped when it is missing unless
 * {@code dbollo.it.required=true}.
 */
public final class DbolloTestServer implements AutoCloseable {

    private final Path binary;
    private final Path dataDir;
    private final int port;
    private final HttpClient http = HttpClient.newBuilder()
            .version(HttpClient.Version.HTTP_1_1)
            .cookieHandler(new CookieManager())
            .connectTimeout(Duration.ofSeconds(2))
            .build();
    private Process process;

    private DbolloTestServer(Path binary, Path dataDir, int port) {
        this.binary = binary;
        this.dataDir = dataDir;
        this.port = port;
    }

    /** Starts a server on a free port with an empty database in {@code dataDir}. */
    public static DbolloTestServer start(Path dataDir) throws Exception {
        DbolloTestServer s = new DbolloTestServer(binary(), dataDir, freePort());
        s.startProcess();
        return s;
    }

    public static Path binary() {
        String p = System.getProperty("dbollo.server.binary");
        if (p == null || p.isBlank() || p.startsWith("${")) {
            p = System.getenv("DBOLLO_SERVER_BINARY");
        }
        boolean required = Boolean.parseBoolean(System.getProperty("dbollo.it.required", "false"));
        boolean ok = p != null && !p.isBlank() && Files.isExecutable(Path.of(p));
        if (!ok) {
            String msg = "dbollo server binary not found; build it with `cd server && go build -o ../bin/dbollo ./cmd/dbollo` "
                    + "and pass -Ddbollo.server.binary=<path>";
            if (required) {
                Assertions.fail(msg);
            }
            Assumptions.abort(msg);
        }
        return Path.of(p).toAbsolutePath();
    }

    private static int freePort() throws IOException {
        try (ServerSocket ss = new ServerSocket(0)) {
            return ss.getLocalPort();
        }
    }

    private void startProcess() throws Exception {
        Files.createDirectories(dataDir);
        ProcessBuilder pb = new ProcessBuilder(binary.toString(), "-addr", "127.0.0.1:" + port, "-data", dataDir.toString());
        pb.environment().put("DBOLLO_ADMIN_PASSWORD", "admin123");
        pb.redirectErrorStream(true);
        pb.redirectOutput(ProcessBuilder.Redirect.appendTo(dataDir.resolve("server.log").toFile()));
        process = pb.start();
        long deadline = System.nanoTime() + Duration.ofSeconds(15).toNanos();
        while (true) {
            try {
                HttpResponse<String> r = http.send(HttpRequest.newBuilder(uri("/healthz")).build(),
                        HttpResponse.BodyHandlers.ofString());
                if (r.statusCode() == 200) {
                    break;
                }
            } catch (IOException notYet) {
                // still starting
            }
            if (!process.isAlive()) {
                throw new IllegalStateException("dbollo server exited: " + Files.readString(dataDir.resolve("server.log")));
            }
            if (System.nanoTime() > deadline) {
                throw new IllegalStateException("dbollo server did not start");
            }
            Thread.sleep(50);
        }
        call("POST", "/api/login", Map.of("username", "admin", "password", "admin123"));
    }

    /** Kills the server; the data directory stays. */
    public void stop() throws InterruptedException {
        if (process != null && process.isAlive()) {
            process.destroy();
            if (!process.waitFor(5, java.util.concurrent.TimeUnit.SECONDS)) {
                process.destroyForcibly().waitFor();
            }
        }
    }

    /** Starts the server again on the same port and data directory. */
    public void restart() throws Exception {
        stop();
        startProcess();
    }

    public boolean isRunning() {
        return process != null && process.isAlive();
    }

    @Override
    public void close() {
        try {
            stop();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    public String url() {
        return "http://127.0.0.1:" + port;
    }

    private URI uri(String path) {
        return URI.create(url() + path);
    }

    private static String seg(String s) {
        return URLEncoder.encode(s, StandardCharsets.UTF_8).replace("+", "%20");
    }

    /** Calls the management API as admin and returns the parsed JSON body. */
    public Object call(String method, String path, Object body) throws IOException, InterruptedException {
        HttpRequest.Builder b = HttpRequest.newBuilder(uri(path)).header("Content-Type", "application/json");
        b.method(method, body == null ? HttpRequest.BodyPublishers.noBody()
                : HttpRequest.BodyPublishers.ofString(Json.write(body), StandardCharsets.UTF_8));
        HttpResponse<String> r = http.send(b.build(), HttpResponse.BodyHandlers.ofString(StandardCharsets.UTF_8));
        if (r.statusCode() / 100 != 2) {
            throw new IllegalStateException(method + " " + path + " -> HTTP " + r.statusCode() + ": " + r.body());
        }
        return r.body().isBlank() ? null : Json.parse(r.body());
    }

    private String nsPath(String app, String env, String ns) {
        return "/api/apps/" + seg(app) + "/envs/" + seg(env) + "/clusters/default/namespaces/" + seg(ns);
    }

    /** Creates an app with the server's default client auth mode (enforce: clients need a token). */
    public void createApp(String app) throws Exception {
        call("POST", "/api/apps", Map.of("id", app, "name", app));
    }

    /** Creates an app with a client auth mode: off, warn or enforce. */
    public void createApp(String app, String clientAuthMode) throws Exception {
        call("POST", "/api/apps", Map.of("id", app, "name", app, "clientAuthMode", clientAuthMode));
    }

    /** Changes an app's client auth mode: off, warn or enforce. */
    public void setClientAuth(String app, String mode) throws Exception {
        call("PUT", "/api/apps/" + seg(app), Map.of("name", app, "clientAuthMode", mode));
    }

    public void createNamespace(String app, String ns, String format) throws Exception {
        call("POST", "/api/apps/" + seg(app) + "/namespaces", Map.of("name", ns, "format", format));
    }

    public void setItem(String app, String env, String ns, String key, String value) throws Exception {
        call("PUT", nsPath(app, env, ns) + "/items/" + seg(key), Map.of("value", value));
    }

    public void setSecret(String app, String env, String ns, String key, String value) throws Exception {
        call("PUT", nsPath(app, env, ns) + "/items/" + seg(key), Map.of("value", value, "secret", true));
    }

    public void deleteItem(String app, String env, String ns, String key) throws Exception {
        call("DELETE", nsPath(app, env, ns) + "/items/" + seg(key), null);
    }

    /** Replaces the whole draft as text (properties text, or a json / yaml / text document). */
    public void setText(String app, String env, String ns, String text) throws Exception {
        call("PUT", nsPath(app, env, ns) + "/text", Map.of("text", text));
    }

    /** Publishes the draft to everyone; returns the release id. */
    public long publish(String app, String env, String ns) throws Exception {
        return releaseId(call("POST", nsPath(app, env, ns) + "/publish", Map.of("title", "test")));
    }

    /** Publishes the draft as a gray release for instances with one of these labels. */
    public long publishGrayToLabels(String app, String env, String ns, String... labels) throws Exception {
        Map<String, Object> gray = new LinkedHashMap<>();
        gray.put("labels", List.of(labels));
        gray.put("ips", List.of());
        gray.put("percent", 0);
        return releaseId(call("POST", nsPath(app, env, ns) + "/publish", Map.of("title", "gray", "gray", gray)));
    }

    public long promoteGray(String app, String env, String ns) throws Exception {
        return releaseId(call("POST", nsPath(app, env, ns) + "/gray/promote", null));
    }

    public void abortGray(String app, String env, String ns) throws Exception {
        call("POST", nsPath(app, env, ns) + "/gray/abort", null);
    }

    /** Creates a client token and returns its secret ({@code dbk_...}). */
    public String createClientToken(String app) throws Exception {
        Map<?, ?> t = (Map<?, ?>) call("POST", "/api/apps/" + seg(app) + "/tokens",
                Map.of("name", "it-" + System.nanoTime(), "scope", "client"));
        return (String) t.get("token");
    }

    private static long releaseId(Object res) {
        if (res instanceof Map<?, ?> m) {
            Object rel = m.get("release");
            if (rel instanceof Map<?, ?> rm && rm.get("id") instanceof Number n) {
                return n.longValue();
            }
            if (m.get("id") instanceof Number n) {
                return n.longValue();
            }
        }
        throw new IllegalStateException("no release in " + res);
    }
}
