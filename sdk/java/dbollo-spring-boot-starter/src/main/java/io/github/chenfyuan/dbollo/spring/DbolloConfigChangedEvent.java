package io.github.chenfyuan.dbollo.spring;

import io.github.chenfyuan.dbollo.client.ConfigChangeEvent;
import io.github.chenfyuan.dbollo.client.DbolloClient;
import org.springframework.context.ApplicationEvent;

import java.util.Set;

/**
 * Published in the application context after a namespace changed and {@code @Value} fields and
 * {@code @ConfigurationProperties} beans have been updated. Listen with {@code @EventListener}.
 */
public class DbolloConfigChangedEvent extends ApplicationEvent {

    private final transient ConfigChangeEvent change;
    private final Set<String> changedPropertyKeys;

    public DbolloConfigChangedEvent(DbolloClient client, ConfigChangeEvent change, Set<String> changedPropertyKeys) {
        super(client);
        this.change = change;
        this.changedPropertyKeys = Set.copyOf(changedPropertyKeys);
    }

    /** The namespace that changed. */
    public String getNamespace() {
        return change.namespace();
    }

    /** Raw item changes, as the client saw them (a YAML or JSON namespace reports its whole body as {@code content}). */
    public ConfigChangeEvent getChange() {
        return change;
    }

    /**
     * Keys of the Spring {@code Environment} whose value changed, after YAML/JSON flattening and namespace
     * precedence. Can be empty, for example when a lower-priority namespace changed a key that a higher one overrides.
     */
    public Set<String> getChangedPropertyKeys() {
        return changedPropertyKeys;
    }

    public boolean isChanged(String propertyKey) {
        return changedPropertyKeys.contains(propertyKey);
    }

    @Override
    public DbolloClient getSource() {
        return (DbolloClient) super.getSource();
    }
}
