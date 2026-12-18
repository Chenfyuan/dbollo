package io.github.chenfyuan.dbollo.client;

/**
 * Called after a namespace's new values are visible through the client.
 * Listeners run one at a time, in registration order, on the client's
 * listener executor; an exception thrown by one listener is logged and does
 * not stop the others.
 */
@FunctionalInterface
public interface ConfigChangeListener {
    void onChange(ConfigChangeEvent event);
}
