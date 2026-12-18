package io.github.chenfyuan.dbollo.client;

/**
 * One changed key. {@code oldValue} is null for {@link ChangeType#ADDED},
 * {@code newValue} is null for {@link ChangeType#DELETED}.
 */
public record ConfigChange(String key, ChangeType type, String oldValue, String newValue) {
}
