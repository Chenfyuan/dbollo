package io.github.chenfyuan.dbollo.spring;

import io.github.chenfyuan.dbollo.client.DbolloClient;
import io.github.chenfyuan.dbollo.spring.internal.RefreshCoordinator;
import io.github.chenfyuan.dbollo.spring.internal.ValueRefresher;
import org.springframework.beans.factory.ObjectProvider;
import org.springframework.boot.autoconfigure.AutoConfiguration;
import org.springframework.boot.autoconfigure.condition.ConditionalOnMissingBean;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.boot.context.properties.EnableConfigurationProperties;
import org.springframework.context.ApplicationContext;
import org.springframework.context.annotation.Bean;
import org.springframework.core.env.ConfigurableEnvironment;
import org.springframework.core.env.PropertySource;

/**
 * Exposes the {@link DbolloClient} that {@link DbolloEnvironmentListener} started as a bean and wires hot
 * updates of {@code @Value} and {@code @ConfigurationProperties}.
 */
@AutoConfiguration
@ConditionalOnProperty(prefix = DbolloProperties.PREFIX, name = "enabled", havingValue = "true", matchIfMissing = true)
@EnableConfigurationProperties(DbolloProperties.class)
public class DbolloAutoConfiguration {

    @Bean(destroyMethod = "close")
    @ConditionalOnMissingBean
    @ConditionalOnDbolloPropertySource
    public DbolloClient dbolloClient(ConfigurableEnvironment environment) {
        return propertySource(environment).getSource();
    }

    @Bean
    @ConditionalOnDbolloPropertySource
    public static ValueRefresher dbolloValueRefresher() {
        return new ValueRefresher();
    }

    @Bean
    @ConditionalOnDbolloPropertySource
    public RefreshCoordinator dbolloRefreshCoordinator(ApplicationContext context, ConfigurableEnvironment environment,
                                                       DbolloProperties properties,
                                                       ObjectProvider<ValueRefresher> valueRefresher) {
        return new RefreshCoordinator(context, environment, propertySource(environment), properties, valueRefresher);
    }

    static DbolloPropertySource propertySource(ConfigurableEnvironment environment) {
        PropertySource<?> ps = environment.getPropertySources().get(DbolloPropertySource.NAME);
        if (!(ps instanceof DbolloPropertySource d)) {
            throw new IllegalStateException("Dbollo property source is missing");
        }
        return d;
    }
}
