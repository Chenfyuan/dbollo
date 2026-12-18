package io.github.chenfyuan.dbollo.client;

/** How the client learns about new releases. */
public enum Transport {
    /**
     * Server-Sent Events first; switch to long polling when the stream cannot
     * be used (for example a proxy that buffers or rejects
     * {@code text/event-stream}), and try SSE again later.
     */
    AUTO,
    /** Server-Sent Events only ({@code GET /v1/watch}). */
    SSE,
    /** Long polling only ({@code GET /v1/notifications}), as Apollo clients do. */
    LONG_POLLING
}
