package io.github.chenfyuan.dbollo.client;

/** Thrown when the client cannot load its configuration. */
public class DbolloException extends RuntimeException {
    private static final long serialVersionUID = 1L;

    public DbolloException(String message) {
        super(message);
    }

    public DbolloException(String message, Throwable cause) {
        super(message, cause);
    }
}
