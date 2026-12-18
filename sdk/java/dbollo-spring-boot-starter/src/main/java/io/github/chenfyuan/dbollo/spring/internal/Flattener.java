package io.github.chenfyuan.dbollo.spring.internal;

import io.github.chenfyuan.dbollo.client.ConfigSnapshot;
import io.github.chenfyuan.dbollo.client.internal.Json;
import org.springframework.boot.env.YamlPropertySourceLoader;
import org.springframework.core.env.EnumerablePropertySource;
import org.springframework.core.env.PropertySource;
import org.springframework.core.io.ByteArrayResource;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Turns a namespace into flat Spring property keys ({@code a.b.c}, {@code list[0]}). */
public final class Flattener {

    private Flattener() {
    }

    public static Map<String, String> flatten(ConfigSnapshot snap) {
        String format = snap.format();
        if (snap.isProperties()) {
            return new LinkedHashMap<>(snap.configurations());
        }
        String body = snap.content();
        if (body == null || body.isBlank()) {
            return Map.of();
        }
        return switch (format) {
            case "yaml", "yml" -> yaml(snap.namespace(), body);
            case "json" -> json(body);
            default -> Map.of();
        };
    }

    static Map<String, String> yaml(String ns, String body) {
        List<PropertySource<?>> docs;
        try {
            docs = new YamlPropertySourceLoader().load("dbollo:" + ns,
                    new ByteArrayResource(body.getBytes(StandardCharsets.UTF_8), "dbollo namespace " + ns));
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        Map<String, String> out = new LinkedHashMap<>();
        for (PropertySource<?> doc : docs) {
            if (doc instanceof EnumerablePropertySource<?> e) {
                for (String name : e.getPropertyNames()) {
                    Object v = e.getProperty(name);
                    out.put(name, v == null ? "" : v.toString());
                }
            }
        }
        return out;
    }

    static Map<String, String> json(String body) {
        Object root = Json.parse(body);
        if (!(root instanceof Map)) {
            throw new IllegalArgumentException("a JSON namespace must hold an object at the top level");
        }
        Map<String, String> out = new LinkedHashMap<>();
        walk("", root, out);
        return out;
    }

    private static void walk(String path, Object node, Map<String, String> out) {
        if (node instanceof Map<?, ?> map) {
            if (map.isEmpty() && !path.isEmpty()) {
                out.put(path, "");
            }
            for (Map.Entry<?, ?> e : map.entrySet()) {
                String key = String.valueOf(e.getKey());
                walk(path.isEmpty() ? key : path + "." + key, e.getValue(), out);
            }
        } else if (node instanceof List<?> list) {
            if (list.isEmpty()) {
                out.put(path, "");
            }
            for (int i = 0; i < list.size(); i++) {
                walk(path + "[" + i + "]", list.get(i), out);
            }
        } else {
            out.put(path, node == null ? "" : node.toString());
        }
    }
}
