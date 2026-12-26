/** Key that holds the body of json, yaml and text namespaces. */
export const CONTENT_KEY = 'content';

/** How the client learns about new releases. */
export type Transport = 'auto' | 'sse' | 'long-polling';

export type ChangeType = 'added' | 'modified' | 'deleted';

/** One changed key. */
export interface ConfigChange {
  readonly key: string;
  readonly type: ChangeType;
  readonly oldValue: string | undefined;
  readonly newValue: string | undefined;
}

/** Delivered to change listeners after a namespace was updated. */
export interface ConfigChangeEvent {
  readonly namespace: string;
  readonly releaseId: number;
  readonly version: number;
  readonly gray: boolean;
  readonly changes: readonly ConfigChange[];
  /** Keys of `changes`, in order. */
  readonly changedKeys: readonly string[];
  isChanged(key: string): boolean;
  getChange(key: string): ConfigChange | undefined;
}

/** One namespace as last received. */
export interface ConfigSnapshot {
  readonly namespace: string;
  /** `properties`, `json`, `yaml` or `text`. */
  readonly format: string;
  /** Id of the release in effect for this instance (0 when none). */
  readonly releaseId: number;
  /** Version number of that release within the namespace. */
  readonly version: number;
  /** Whether the release is a gray release. */
  readonly gray: boolean;
  /** Keys and values; document formats keep their body under `content`. */
  readonly configurations: Readonly<Record<string, string>>;
  /** Secret keys the server withheld because the client has no valid token. */
  readonly redacted: readonly string[];
  /** True when the values came from the local cache file, not the server. */
  readonly fromCache: boolean;
}

/** Minimal logger; `console` works. */
export interface Logger {
  debug(message: string): void;
  info(message: string): void;
  warn(message: string): void;
  error(message: string, err?: unknown): void;
}

export interface DbolloOptions {
  /** Base URL of the server, e.g. `http://dbollo.internal:8080`. Required. */
  server: string;
  /** Application id. Required. */
  app: string;
  /** Environment, e.g. `DEV` or `PRO`. Required. */
  env: string;
  /** Defaults to `default`. */
  cluster?: string;
  /** Namespaces in priority order; defaults to `['application']`. */
  namespaces?: string[];
  /** Client access token (`dbk_...`), needed for secret items or when the app requires auth. */
  token?: string;
  /** Defaults to `hostname-pid`. */
  instanceId?: string;
  /** Reported IP for IP gray rules; defaults to the address the server sees. */
  ip?: string;
  /** Gray labels such as `canary`. */
  labels?: string[];
  /**
   * Follow a release tag (e.g. `stable`) in every namespace that has it;
   * namespaces without the tag serve their normal release.
   */
  tag?: string;
  /** Directory for last known configs (same format as the Go, Java and Python SDKs); unset disables it. */
  cacheDir?: string;
  /** `auto` (default): SSE, falling back to long polling when SSE cannot get through. */
  transport?: Transport;
  /** Milliseconds; default 10 000. Also the time allowed for response headers. */
  requestTimeoutMs?: number;
  /** Milliseconds; default 60 000. */
  longPollTimeoutMs?: number;
  /** Reconnect when the event stream has been silent this long (the server pings every 20 s). Default 70 000. */
  sseIdleTimeoutMs?: number;
  /** Background ETag check of every namespace; 0 disables. Default 300 000. */
  refreshIntervalMs?: number;
  /** Default 30 000. */
  maxBackoffMs?: number;
  /** In `auto` mode, how long to stay on long polling before trying SSE again. Default 300 000. */
  sseRetryAfterMs?: number;
  /** Custom fetch, e.g. one bound to an undici proxy agent. Defaults to the global fetch. */
  fetch?: typeof fetch;
  /** Parses YAML for `flatten` / `getDocument`; defaults to the optional `yaml` package when installed. */
  parseYaml?: (text: string) => unknown;
  /** Defaults to warnings and errors on the console. */
  logger?: Logger;
}

/** Options after defaults were applied. */
export interface ResolvedOptions {
  readonly server: string;
  readonly app: string;
  readonly env: string;
  readonly cluster: string;
  readonly namespaces: readonly string[];
  readonly token: string | undefined;
  readonly instanceId: string;
  readonly ip: string | undefined;
  readonly labels: readonly string[];
  readonly tag: string | undefined;
  readonly cacheDir: string | undefined;
  readonly transport: Transport;
  readonly requestTimeoutMs: number;
  readonly longPollTimeoutMs: number;
  readonly sseIdleTimeoutMs: number;
  readonly refreshIntervalMs: number;
  readonly maxBackoffMs: number;
  readonly sseRetryAfterMs: number;
}

/** Raised when configuration cannot be loaded or refreshed. */
export class DbolloError extends Error {
  constructor(message: string, options?: { cause?: unknown }) {
    super(message, options);
    this.name = 'DbolloError';
  }
}

/** The server answered with an unexpected HTTP status. */
export class HttpStatusError extends DbolloError {
  readonly status: number;
  constructor(status: number, detail = '') {
    super(`HTTP ${status}${detail ? `: ${detail}` : ''}`);
    this.name = 'HttpStatusError';
    this.status = status;
  }
}
