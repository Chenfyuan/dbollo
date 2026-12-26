package io.github.chenfyuan.dbollo.spring;

import io.github.chenfyuan.dbollo.client.DbolloClient;
import io.github.chenfyuan.dbollo.client.DbolloException;
import io.github.chenfyuan.dbollo.client.DbolloOptions;
import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;
import org.springframework.boot.context.event.ApplicationEnvironmentPreparedEvent;
import org.springframework.boot.context.properties.bind.Binder;
import org.springframework.context.ApplicationListener;
import org.springframework.core.Ordered;
import org.springframework.core.env.ConfigurableEnvironment;
import org.springframework.util.StringUtils;

import java.nio.file.Path;

/**
 * Loads Dbollo before the application context is created, so its values are visible to {@code @Value},
 * {@code @ConfigurationProperties}, {@code @ConditionalOnProperty} and everything else that reads the
 * {@code Environment}. Runs right after Spring Boot has read {@code application.properties}/{@code .yml}
 * (all environment post-processors run before it), and works the same on Spring Boot 3 and 4.
 */
public class DbolloEnvironmentListener implements ApplicationListener<ApplicationEnvironmentPreparedEvent>, Ordered {

    /** Just after Spring Boot's EnvironmentPostProcessorApplicationListener (HIGHEST_PRECEDENCE + 10). */
    public static final int ORDER = Ordered.HIGHEST_PRECEDENCE + 11;

    private static final Log log = LogFactory.getLog(DbolloEnvironmentListener.class);

    @Override
    public int getOrder() {
        return ORDER;
    }

    @Override
    public void onApplicationEvent(ApplicationEnvironmentPreparedEvent event) {
        ConfigurableEnvironment environment = event.getEnvironment();
        if (environment.getPropertySources().contains(DbolloPropertySource.NAME)) {
            return;
        }
        DbolloProperties props = bind(environment);
        if (!props.isEnabled() || !StringUtils.hasText(props.getServer())) {
            return;
        }
        DbolloOptions options = toOptions(props, environment);
        DbolloClient client;
        try {
            client = DbolloClient.start(options);
        } catch (DbolloException e) {
            if (props.isFailFast()) {
                throw e;
            }
            log.warn("Dbollo is unavailable and dbollo.fail-fast=false, starting without it: " + e.getMessage());
            return;
        }
        environment.getPropertySources().addFirst(new DbolloPropertySource(client));
        log.info("Dbollo loaded " + options.app() + "/" + options.env() + "/" + options.cluster() + " "
                + options.namespaces() + " from " + options.server());
    }

    static DbolloProperties bind(ConfigurableEnvironment environment) {
        return Binder.get(environment).bind(DbolloProperties.PREFIX, DbolloProperties.class)
                .orElseGet(DbolloProperties::new);
    }

    static DbolloOptions toOptions(DbolloProperties p, ConfigurableEnvironment environment) {
        String app = StringUtils.hasText(p.getApp()) ? p.getApp() : environment.getProperty("spring.application.name");
        if (!StringUtils.hasText(app)) {
            throw new IllegalStateException("dbollo.app is not set and spring.application.name is empty");
        }
        if (!StringUtils.hasText(p.getEnv())) {
            throw new IllegalStateException("dbollo.env is not set (for example DEV, FAT, UAT or PRO)");
        }
        Path cache = null;
        if (p.isCacheEnabled()) {
            cache = p.getCacheDir() != null ? p.getCacheDir()
                    : Path.of(System.getProperty("user.home"), ".dbollo", "cache");
        }
        DbolloOptions.Builder b = DbolloOptions.builder()
                .server(p.getServer())
                .app(app)
                .env(p.getEnv())
                .cluster(p.getCluster())
                .namespaces(p.getNamespaces())
                .token(p.getToken())
                .labels(p.getLabels())
                .tag(p.getTag())
                .cacheDir(cache)
                .transport(p.getTransport())
                .refreshInterval(p.getRefreshInterval())
                .maxBackoff(p.getMaxBackoff())
                .connectTimeout(p.getConnectTimeout())
                .requestTimeout(p.getRequestTimeout());
        if (StringUtils.hasText(p.getInstanceId())) {
            b.instanceId(p.getInstanceId());
        }
        if (StringUtils.hasText(p.getIp())) {
            b.ip(p.getIp());
        }
        return b.build();
    }
}
