package io.github.chenfyuan.dbollo.client.internal;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.AtomicMoveNotSupportedException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * Last known config per namespace, one JSON file each. The file name and
 * layout match the Go SDK ({@code app+env+cluster+ns.json} with fields
 * namespace, format, releaseId, version, gray, configurations), so both
 * SDKs can share a cache directory.
 */
public final class LocalCache {

    /** Plain data read back from a cache file. */
    public record Entry(String namespace, String format, long releaseId, long version, boolean gray,
                        Map<String, String> configurations) {
    }

    private final Path dir;
    private final String app;
    private final String env;
    private final String cluster;

    public LocalCache(Path dir, String app, String env, String cluster) {
        this.dir = dir;
        this.app = app;
        this.env = env;
        this.cluster = cluster;
    }

    public boolean enabled() {
        return dir != null;
    }

    public Path path(String ns) {
        String name = (app + "+" + env + "+" + cluster + "+" + ns + ".json").replace('/', '_').replace('\\', '_');
        return dir.resolve(name);
    }

    public void write(Entry e) throws IOException {
        if (dir == null) {
            return;
        }
        createPrivateDir(dir);
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("namespace", e.namespace());
        m.put("format", e.format());
        m.put("releaseId", e.releaseId());
        m.put("version", e.version());
        m.put("gray", e.gray());
        m.put("configurations", e.configurations());
        Path target = path(e.namespace());
        Path tmp = target.resolveSibling(target.getFileName() + ".tmp");
        Files.writeString(tmp, Json.write(m), StandardCharsets.UTF_8);
        restrict(tmp);
        try {
            Files.move(tmp, target, StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
        } catch (AtomicMoveNotSupportedException ex) {
            Files.move(tmp, target, StandardCopyOption.REPLACE_EXISTING);
        }
    }

    public Entry read(String ns) throws IOException {
        if (dir == null) {
            throw new IOException("cache disabled");
        }
        Map<String, Object> m = Json.parseObject(Files.readString(path(ns), StandardCharsets.UTF_8));
        Map<String, String> cfg = new LinkedHashMap<>();
        Object c = m.get("configurations");
        if (c instanceof Map<?, ?> cm) {
            for (Map.Entry<?, ?> en : cm.entrySet()) {
                cfg.put(String.valueOf(en.getKey()), en.getValue() == null ? null : String.valueOf(en.getValue()));
            }
        }
        return new Entry(ns, str(m.get("format")), num(m.get("releaseId")), num(m.get("version")),
                Boolean.TRUE.equals(m.get("gray")), cfg);
    }

    static String str(Object o) {
        return o == null ? null : o.toString();
    }

    static long num(Object o) {
        return o instanceof Number n ? n.longValue() : 0L;
    }

    private static void createPrivateDir(Path dir) throws IOException {
        if (Files.isDirectory(dir)) {
            return;
        }
        Files.createDirectories(dir);
        try {
            Files.setPosixFilePermissions(dir, PosixFilePermissions.fromString("rwx------"));
        } catch (UnsupportedOperationException ignored) {
            // not a POSIX file system
        }
    }

    private static void restrict(Path file) throws IOException {
        try {
            Files.setPosixFilePermissions(file, PosixFilePermissions.fromString("rw-------"));
        } catch (UnsupportedOperationException ignored) {
            // not a POSIX file system
        }
    }

    /** Helper for callers that only need the list type. */
    public static List<String> list(Object o) {
        List<String> out = new ArrayList<>();
        if (o instanceof List<?> l) {
            for (Object v : l) {
                out.add(String.valueOf(v));
            }
        }
        return out;
    }
}
