package io.github.chenfyuan.dbollo.client;

import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/**
 * One namespace as last received.
 *
 * @param namespace      namespace name
 * @param format         {@code properties}, {@code json}, {@code yaml} or {@code text}
 * @param releaseId      id of the release in effect for this instance (0 when none)
 * @param version        version number of that release within the namespace
 * @param gray           whether the release is a gray release
 * @param configurations keys and values; document formats keep their body under {@code content}
 * @param redacted       secret keys the server withheld because the client has no valid token
 * @param fromCache      true when the values came from the local cache file, not the server
 */
public record ConfigSnapshot(String namespace, String format, long releaseId, long version, boolean gray,
                             Map<String, String> configurations, List<String> redacted, boolean fromCache) {

    /** Key that holds the body of json, yaml and text namespaces. */
    public static final String CONTENT_KEY = "content";

    public ConfigSnapshot {
        configurations = java.util.Collections.unmodifiableMap(new TreeMap<>(configurations));
        redacted = redacted == null ? List.of() : List.copyOf(redacted);
        format = format == null || format.isEmpty() ? "properties" : format;
    }

    public boolean isProperties() {
        return "properties".equals(format);
    }

    /** The document body for json / yaml / text namespaces, or null. */
    public String content() {
        return configurations.get(CONTENT_KEY);
    }

    ConfigSnapshot withFromCache(boolean cached) {
        return new ConfigSnapshot(namespace, format, releaseId, version, gray, configurations, redacted, cached);
    }
}
