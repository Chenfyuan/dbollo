package io.github.chenfyuan.dbollo.spring.internal;

import io.github.chenfyuan.dbollo.client.ConfigChangeEvent;
import io.github.chenfyuan.dbollo.spring.DbolloConfigChangedEvent;
import io.github.chenfyuan.dbollo.spring.DbolloProperties;
import io.github.chenfyuan.dbollo.spring.DbolloPropertySource;
import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;
import org.springframework.beans.factory.DisposableBean;
import org.springframework.beans.factory.ObjectProvider;
import org.springframework.beans.factory.SmartInitializingSingleton;
import org.springframework.boot.context.properties.ConfigurationPropertiesBean;
import org.springframework.boot.context.properties.bind.BindMethod;
import org.springframework.boot.context.properties.bind.Bindable;
import org.springframework.boot.context.properties.bind.Binder;
import org.springframework.boot.context.properties.source.ConfigurationPropertyName;
import org.springframework.context.ApplicationContext;
import org.springframework.core.env.ConfigurableEnvironment;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.BiConsumer;

/**
 * After a namespace changes: re-injects {@code @Value}, re-binds {@code @ConfigurationProperties}, then publishes
 * {@link DbolloConfigChangedEvent}.
 */
public class RefreshCoordinator implements SmartInitializingSingleton, DisposableBean {

    private static final Log log = LogFactory.getLog(RefreshCoordinator.class);

    private final ApplicationContext context;
    private final ConfigurableEnvironment environment;
    private final DbolloPropertySource propertySource;
    private final DbolloProperties properties;
    private final ObjectProvider<ValueRefresher> valueRefresher;
    private final BiConsumer<ConfigChangeEvent, Set<String>> callback = this::onChange;

    public RefreshCoordinator(ApplicationContext context, ConfigurableEnvironment environment,
                              DbolloPropertySource propertySource, DbolloProperties properties,
                              ObjectProvider<ValueRefresher> valueRefresher) {
        this.context = context;
        this.environment = environment;
        this.propertySource = propertySource;
        this.properties = properties;
        this.valueRefresher = valueRefresher;
    }

    @Override
    public void afterSingletonsInstantiated() {
        propertySource.addChangeCallback(callback);
    }

    @Override
    public void destroy() {
        propertySource.removeChangeCallback(callback);
    }

    void onChange(ConfigChangeEvent event, Set<String> keys) {
        if (!keys.isEmpty()) {
            if (properties.isAutoUpdateInjectedValues()) {
                ValueRefresher refresher = valueRefresher.getIfAvailable();
                if (refresher != null) {
                    refresher.refresh(keys);
                }
            }
            if (properties.isAutoRebindConfigurationProperties()) {
                rebind(keys);
            }
            log.info("Dbollo namespace " + event.namespace() + " release " + event.releaseId()
                    + " changed " + keys);
        }
        context.publishEvent(new DbolloConfigChangedEvent(propertySource.getSource(), event, keys));
    }

    private void rebind(Set<String> keys) {
        List<ConfigurationPropertyName> changed = new ArrayList<>();
        for (String k : keys) {
            try {
                changed.add(ConfigurationPropertyName.adapt(k, '.'));
            } catch (RuntimeException ignored) {
                // not a name @ConfigurationProperties could bind to
            }
        }
        if (changed.isEmpty()) {
            return;
        }
        Map<String, ConfigurationPropertiesBean> beans = ConfigurationPropertiesBean.getAll(context);
        Binder binder = Binder.get(environment);
        for (ConfigurationPropertiesBean bean : beans.values()) {
            String prefix = bean.getAnnotation().prefix();
            if (prefix.isEmpty()) {
                prefix = bean.getAnnotation().value();
            }
            if (!covers(prefix, changed)) {
                continue;
            }
            Bindable<?> target = bean.asBindTarget();
            if (target.getBindMethod() == BindMethod.VALUE_OBJECT) {
                log.warn("Dbollo cannot update @ConfigurationProperties bean '" + bean.getName()
                        + "' because it is bound through its constructor; it keeps its startup values");
                continue;
            }
            try {
                binder.bind(prefix, target);
            } catch (RuntimeException e) {
                log.error("Dbollo could not re-bind @ConfigurationProperties bean '" + bean.getName() + "'", e);
            }
        }
    }

    private static boolean covers(String prefix, List<ConfigurationPropertyName> changed) {
        if (prefix.isEmpty()) {
            return true;
        }
        ConfigurationPropertyName p = ConfigurationPropertyName.of(prefix);
        for (ConfigurationPropertyName c : changed) {
            if (p.equals(c) || p.isAncestorOf(c)) {
                return true;
            }
        }
        return false;
    }
}
