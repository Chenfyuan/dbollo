package io.github.chenfyuan.dbollo.client;

import java.util.LinkedHashSet;
import java.util.List;
import java.util.Optional;
import java.util.Set;

/**
 * Delivered to {@link ConfigChangeListener}s after a namespace has been
 * updated in the client. For json / yaml / text namespaces the whole body is
 * one key, {@code content}.
 *
 * @param namespace the namespace that changed
 * @param releaseId the release now in effect for this instance
 * @param version   the release's version number within the namespace
 * @param gray      whether that release is a gray release
 * @param changes   changed keys, sorted by key
 */
public record ConfigChangeEvent(String namespace, long releaseId, long version, boolean gray, List<ConfigChange> changes) {

    public ConfigChangeEvent {
        changes = List.copyOf(changes);
    }

    /** Keys that were added, modified or deleted. */
    public Set<String> changedKeys() {
        Set<String> keys = new LinkedHashSet<>();
        for (ConfigChange c : changes) {
            keys.add(c.key());
        }
        return keys;
    }

    public boolean isChanged(String key) {
        return getChange(key).isPresent();
    }

    public Optional<ConfigChange> getChange(String key) {
        for (ConfigChange c : changes) {
            if (c.key().equals(key)) {
                return Optional.of(c);
            }
        }
        return Optional.empty();
    }
}
