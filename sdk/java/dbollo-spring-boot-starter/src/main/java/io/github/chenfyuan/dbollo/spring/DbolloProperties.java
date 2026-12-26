package io.github.chenfyuan.dbollo.spring;

import io.github.chenfyuan.dbollo.client.Transport;
import org.springframework.boot.context.properties.ConfigurationProperties;

import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;

/**
 * Settings under {@code dbollo.*}. They are read before the application context starts, from
 * {@code application.properties}/{@code application.yml}, system properties, environment variables
 * ({@code DBOLLO_SERVER}, {@code DBOLLO_TOKEN}, ...) or command-line arguments.
 */
@ConfigurationProperties(prefix = DbolloProperties.PREFIX)
public class DbolloProperties {

    public static final String PREFIX = "dbollo";

    /** Turn the integration off without removing the dependency. */
    private boolean enabled = true;

    /** Dbollo server address, for example {@code http://dbollo.internal:8080}. Nothing is loaded when unset. */
    private String server;

    /** App id in Dbollo. Defaults to {@code spring.application.name}. */
    private String app;

    /** Environment such as DEV, FAT, UAT or PRO. */
    private String env;

    /** Cluster name. */
    private String cluster = "default";

    /**
     * Namespaces to load. Earlier namespaces win when two of them define the same key. Properties namespaces are
     * used as they are, YAML and JSON namespaces are flattened into dotted keys, text namespaces are only
     * reachable through {@code DbolloClient#getContent}.
     */
    private List<String> namespaces = new ArrayList<>(List.of("application"));

    /** Client access token ({@code dbk_...}); needed for secret items and for apps that require client auth. */
    private String token;

    /** Gray-release labels of this instance, for example {@code canary}. */
    private List<String> labels = new ArrayList<>();
    /** Release tag to follow, for example {@code stable}; namespaces without it serve their normal release. */
    private String tag;

    /** Instance id reported to the server. Defaults to hostname-pid. */
    private String instanceId;

    /** IP reported to the server, used by IP-based gray rules. Defaults to the server-observed address. */
    private String ip;

    /** Whether to keep a local copy of every namespace so the application can start while the server is down. */
    private boolean cacheEnabled = true;

    /** Where local copies are kept. Defaults to {@code ~/.dbollo/cache}. */
    private Path cacheDir;

    /** How updates are received: AUTO (SSE, falling back to long polling), SSE or LONG_POLLING. */
    private Transport transport = Transport.AUTO;

    /** Periodic re-check of every namespace (cheap 304s), a safety net besides push. Zero turns it off. */
    private Duration refreshInterval = Duration.ofMinutes(5);

    /** Longest wait between reconnect attempts. */
    private Duration maxBackoff = Duration.ofSeconds(30);

    /** Connect timeout for every request. */
    private Duration connectTimeout = Duration.ofSeconds(5);

    /** Timeout for ordinary (non-streaming) requests. */
    private Duration requestTimeout = Duration.ofSeconds(10);

    /** Fail startup when a namespace can be loaded neither from the server nor from the local cache. */
    private boolean failFast = true;

    /** Re-inject {@code @Value} fields and setters when a key they use changes. */
    private boolean autoUpdateInjectedValues = true;

    /** Re-bind JavaBean-style {@code @ConfigurationProperties} beans whose prefix covers a changed key. */
    private boolean autoRebindConfigurationProperties = true;

    public boolean isEnabled() { return enabled; }
    public void setEnabled(boolean enabled) { this.enabled = enabled; }
    public String getServer() { return server; }
    public void setServer(String server) { this.server = server; }
    public String getApp() { return app; }
    public void setApp(String app) { this.app = app; }
    public String getEnv() { return env; }
    public void setEnv(String env) { this.env = env; }
    public String getCluster() { return cluster; }
    public void setCluster(String cluster) { this.cluster = cluster; }
    public List<String> getNamespaces() { return namespaces; }
    public void setNamespaces(List<String> namespaces) { this.namespaces = namespaces; }
    public String getToken() { return token; }
    public void setToken(String token) { this.token = token; }
    public List<String> getLabels() { return labels; }
    public void setLabels(List<String> labels) { this.labels = labels; }
    public String getTag() { return tag; }
    public void setTag(String tag) { this.tag = tag; }
    public String getInstanceId() { return instanceId; }
    public void setInstanceId(String instanceId) { this.instanceId = instanceId; }
    public String getIp() { return ip; }
    public void setIp(String ip) { this.ip = ip; }
    public boolean isCacheEnabled() { return cacheEnabled; }
    public void setCacheEnabled(boolean cacheEnabled) { this.cacheEnabled = cacheEnabled; }
    public Path getCacheDir() { return cacheDir; }
    public void setCacheDir(Path cacheDir) { this.cacheDir = cacheDir; }
    public Transport getTransport() { return transport; }
    public void setTransport(Transport transport) { this.transport = transport; }
    public Duration getRefreshInterval() { return refreshInterval; }
    public void setRefreshInterval(Duration refreshInterval) { this.refreshInterval = refreshInterval; }
    public Duration getMaxBackoff() { return maxBackoff; }
    public void setMaxBackoff(Duration maxBackoff) { this.maxBackoff = maxBackoff; }
    public Duration getConnectTimeout() { return connectTimeout; }
    public void setConnectTimeout(Duration connectTimeout) { this.connectTimeout = connectTimeout; }
    public Duration getRequestTimeout() { return requestTimeout; }
    public void setRequestTimeout(Duration requestTimeout) { this.requestTimeout = requestTimeout; }
    public boolean isFailFast() { return failFast; }
    public void setFailFast(boolean failFast) { this.failFast = failFast; }
    public boolean isAutoUpdateInjectedValues() { return autoUpdateInjectedValues; }
    public void setAutoUpdateInjectedValues(boolean v) { this.autoUpdateInjectedValues = v; }
    public boolean isAutoRebindConfigurationProperties() { return autoRebindConfigurationProperties; }
    public void setAutoRebindConfigurationProperties(boolean v) { this.autoRebindConfigurationProperties = v; }
}
