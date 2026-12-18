package io.github.chenfyuan.dbollo.client.internal;

import java.io.IOException;

/** A non-success HTTP status from the Dbollo server. */
public final class HttpStatusException extends IOException {
    private static final long serialVersionUID = 1L;
    private final int status;

    public HttpStatusException(int status, String message) {
        super("HTTP " + status + (message == null || message.isBlank() ? "" : ": " + message));
        this.status = status;
    }

    public int status() {
        return status;
    }
}
