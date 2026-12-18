package io.github.chenfyuan.dbollo.spring;

import io.github.chenfyuan.dbollo.client.ConfigChangeEvent;
import io.github.chenfyuan.dbollo.client.ConfigSnapshot;
import io.github.chenfyuan.dbollo.client.DbolloClient;
import io.github.chenfyuan.dbollo.spring.internal.Flattener;
import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;
import org.springframework.core.env.EnumerablePropertySource;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.function.BiConsumer;

/**
 * Exposes every loaded Dbollo namespace as one Spring property source and keeps it current as releases arrive.
 * Earlier namespaces win over later ones.
 */
public class DbolloPropertySource extends EnumerablePropertySource<DbolloClient> {

    public static final String NAME = "dbollo";

    private static final Log log = LogFactory.getLog(DbolloPropertySource.class);

    private final Map<String, Map<String, String>> perNamespace = new HashMap<>();
    private final List<BiConsumer<ConfigChangeEvent, Set<String>>> listeners = new CopyOnWriteArrayList<>();
    private volatile Map<String, String> values = Map.of();
    private volatile String[] names = new String[0];

    public DbolloPropertySource(DbolloClient client) {
        super(NAME, client);
        synchronized (this) {
            for (String ns : client.namespaces()) {
                perNamespace.put(ns, flatten(ns, Map.of()));
            }
            rebuild();
        }
        client.addChangeListener(this::onChange);
    }

    /** Adds a callback that runs after this property source has taken in a change. */
    public void addChangeCallback(BiConsumer<ConfigChangeEvent, Set<String>> callback) {
        listeners.add(callback);
    }

    public void removeChangeCallback(BiConsumer<ConfigChangeEvent, Set<String>> callback) {
        listeners.remove(callback);
    }

    @Override
    public Object getProperty(String name) {
        return values.get(name);
    }

    @Override
    public boolean containsProperty(String name) {
        return values.containsKey(name);
    }

    @Override
    public String[] getPropertyNames() {
        return names.clone();
    }

    private void onChange(ConfigChangeEvent event) {
        Set<String> changed;
        synchronized (this) {
            Map<String, String> before = values;
            perNamespace.put(event.namespace(), flatten(event.namespace(), perNamespace.getOrDefault(event.namespace(), Map.of())));
            rebuild();
            changed = diff(before, values);
        }
        for (BiConsumer<ConfigChangeEvent, Set<String>> l : listeners) {
            try {
                l.accept(event, changed);
            } catch (RuntimeException e) {
                log.error("Dbollo change callback failed for namespace " + event.namespace(), e);
            }
        }
    }

    private Map<String, String> flatten(String ns, Map<String, String> previous) {
        ConfigSnapshot snap = getSource().getSnapshot(ns).orElse(null);
        if (snap == null) {
            return Map.of();
        }
        try {
            return Flattener.flatten(snap);
        } catch (RuntimeException e) {
            log.warn("Dbollo namespace " + ns + " (" + snap.format() + ", release " + snap.releaseId()
                    + ") could not be parsed, keeping the previous values: " + e.getMessage());
            return previous;
        }
    }

    private void rebuild() {
        List<String> order = new ArrayList<>(getSource().namespaces());
        Map<String, String> merged = new LinkedHashMap<>();
        for (int i = order.size() - 1; i >= 0; i--) {
            merged.putAll(perNamespace.getOrDefault(order.get(i), Map.of()));
        }
        values = Map.copyOf(merged);
        names = merged.keySet().toArray(new String[0]);
    }

    private static Set<String> diff(Map<String, String> a, Map<String, String> b) {
        Set<String> out = new LinkedHashSet<>();
        for (Map.Entry<String, String> e : a.entrySet()) {
            if (!Objects.equals(e.getValue(), b.get(e.getKey()))) {
                out.add(e.getKey());
            }
        }
        for (String k : b.keySet()) {
            if (!a.containsKey(k)) {
                out.add(k);
            }
        }
        return out;
    }
}
