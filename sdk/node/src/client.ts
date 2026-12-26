import { hostname } from 'node:os';
import { LocalCache, num, strings } from './cache.js';
import { flatten, loadDefaultYaml, parseDocument, type YamlParser } from './flatten.js';
import { diff, isProperties, makeEvent, makeSnapshot } from './snapshot.js';
import {
  CONTENT_KEY,
  DbolloError,
  HttpStatusError,
  type ConfigChangeEvent,
  type ConfigSnapshot,
  type DbolloOptions,
  type Logger,
  type ResolvedOptions,
  type Transport,
} from './types.js';

export const VERSION = '1.4.0';

/** Called after a namespace changed. May return a promise; listeners run one at a time, in order. */
export type ChangeListener = (event: ConfigChangeEvent) => unknown;

const MIN_BACKOFF_MS = 1000;
const BROKEN_STREAMS_BEFORE_FALLBACK = 3;
const NO_DATA = 'event stream closed before any data arrived';

/** The event stream cannot be used at all, so long polling should take over. */
class SseUnusableError extends Error {}
/** No response headers within the request timeout. */
class HeaderTimeoutError extends Error {}
class ClosedError extends Error {}

const defaultLogger: Logger = {
  debug: () => undefined,
  info: () => undefined,
  warn: (m) => console.warn(m),
  error: (m, err) => (err === undefined ? console.error(m) : console.error(m, err)),
};

function list(v: string[] | string | undefined): string[] {
  if (v === undefined) return [];
  const arr = typeof v === 'string' ? v.split(',') : v;
  return arr.map((s) => String(s).trim()).filter((s) => s !== '');
}

function positive(name: string, v: number | undefined, def: number, allowZero = false): number {
  if (v === undefined) return def;
  if (typeof v !== 'number' || !Number.isFinite(v) || v < 0 || (!allowZero && v === 0)) {
    throw new TypeError(`dbollo: ${name} must be a ${allowZero ? 'non-negative' : 'positive'} number`);
  }
  return v;
}

/** Applies defaults and checks the options. */
export function resolveOptions(o: DbolloOptions): ResolvedOptions {
  if (!o || typeof o !== 'object') throw new TypeError('dbollo: options are required');
  for (const k of ['server', 'app', 'env'] as const) {
    if (typeof o[k] !== 'string' || o[k].trim() === '') throw new TypeError(`dbollo: ${k} is required`);
  }
  let server = o.server.trim();
  let url: URL;
  try {
    url = new URL(server);
  } catch {
    throw new TypeError(`dbollo: server is not a valid URL: ${server}`);
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') throw new TypeError('dbollo: server must be an http or https URL');
  server = server.replace(/\/+$/, '');
  const namespaces = list(o.namespaces);
  const transport = o.transport ?? 'auto';
  if (!['auto', 'sse', 'long-polling'].includes(transport)) throw new TypeError(`dbollo: unknown transport ${transport}`);
  return Object.freeze({
    server,
    app: o.app.trim(),
    env: o.env.trim(),
    cluster: o.cluster?.trim() || 'default',
    namespaces: Object.freeze(namespaces.length ? [...new Set(namespaces)] : ['application']),
    token: o.token?.trim() || undefined,
    instanceId: o.instanceId?.trim() || `${hostname()}-${process.pid}`,
    ip: o.ip?.trim() || undefined,
    labels: Object.freeze(list(o.labels)),
    tag: o.tag?.trim() || undefined,
    cacheDir: o.cacheDir || undefined,
    transport,
    requestTimeoutMs: positive('requestTimeoutMs', o.requestTimeoutMs, 10_000),
    longPollTimeoutMs: positive('longPollTimeoutMs', o.longPollTimeoutMs, 60_000),
    sseIdleTimeoutMs: positive('sseIdleTimeoutMs', o.sseIdleTimeoutMs, 70_000),
    refreshIntervalMs: positive('refreshIntervalMs', o.refreshIntervalMs, 300_000, true),
    maxBackoffMs: positive('maxBackoffMs', o.maxBackoffMs, 30_000),
    sseRetryAfterMs: positive('sseRetryAfterMs', o.sseRetryAfterMs, 300_000),
  });
}

function describe(e: unknown): string {
  if (e instanceof Error) {
    const cause = (e as { cause?: unknown }).cause;
    const base = e.message || e.name;
    if (cause instanceof Error && cause.message && !base.includes(cause.message)) return `${base} (${cause.message})`;
    return base;
  }
  return String(e);
}

function errorMessage(body: string): string {
  try {
    const m: unknown = JSON.parse(body);
    if (m && typeof m === 'object' && typeof (m as { error?: unknown }).error === 'string') return (m as { error: string }).error;
  } catch {
    // not JSON
  }
  return body.trim().slice(0, 200);
}

/** Quick re-fetches after a change notification before reconnecting. */
const REFETCH_TRIES = 3;
const REFETCH_WAIT_MS = 200;

/** A change notification named a release the server's answer does not have yet. */
class BehindError extends DbolloError {
  constructor(ns: string, want: number) {
    super(`dbollo: ${ns}: the server answered with the release this client already has, not the notified release ${want}`);
  }
}

function jitter(ms: number): number {
  return ms + Math.random() * Math.max(1, ms / 5);
}

/** Serializes async work; the next task starts after the previous one settled. */
class Mutex {
  private tail: Promise<unknown> = Promise.resolve();
  run<T>(fn: () => Promise<T>): Promise<T> {
    const p = this.tail.then(fn, fn);
    this.tail = p.catch(() => undefined);
    return p;
  }
}

interface Registration {
  readonly listener: ChangeListener;
  readonly namespaces: ReadonlySet<string>;
}

/**
 * Client for the Dbollo configuration center.
 *
 * ```ts
 * const client = await DbolloClient.start({ server: 'http://localhost:8080', app: 'order-service', env: 'DEV' });
 * client.getProperty('timeout');
 * client.onChange((e) => console.log(e.changedKeys));
 * ```
 *
 * Changes are pushed over server-sent events, falling back to long polling
 * when a proxy breaks the event stream. Values are kept in memory, so the
 * getters never touch the network.
 */
/**
 * Set by the server when the app's client auth is in warn mode and the
 * request had no valid token: it was served, but will be refused once the
 * app enforces client auth.
 */
export const AUTH_WARNING_HEADER = 'X-Dbollo-Auth-Warning';

export class DbolloClient {
  readonly options: ResolvedOptions;
  private readonly log: Logger;
  private authWarned = false;
  private readonly fetchFn: typeof fetch;
  private readonly yaml: YamlParser | undefined;
  private readonly cache: LocalCache;
  private readonly snaps = new Map<string, ConfigSnapshot>();
  private readonly etags = new Map<string, string>();
  private listeners: Registration[] = [];
  private readonly refreshLock = new Mutex();
  private dispatch: Promise<void> = Promise.resolve();
  private readonly stop = new AbortController();
  private closed = false;
  private _connected = false;
  private _transport: Exclude<Transport, 'auto'> | undefined;
  private watchDone: Promise<void> = Promise.resolve();
  private refreshTimer: NodeJS.Timeout | undefined;
  private readonly sleepers = new Set<() => void>();

  private constructor(opts: DbolloOptions) {
    this.options = resolveOptions(opts);
    this.log = opts.logger ?? defaultLogger;
    const f = opts.fetch ?? globalThis.fetch;
    if (typeof f !== 'function') throw new TypeError('dbollo: no fetch available; pass the fetch option');
    this.fetchFn = f;
    this.yaml = opts.parseYaml;
    const o = this.options;
    this.cache = new LocalCache(o.cacheDir, o.app, o.env, o.cluster);
  }

  /**
   * Loads every namespace (from the server, or from the local cache when the
   * server cannot be reached) and starts watching for changes.
   *
   * @throws DbolloError when a namespace is available from neither.
   */
  static async start(options: DbolloOptions): Promise<DbolloClient> {
    const c = new DbolloClient(options);
    if (!c.yaml) await loadDefaultYaml();
    await c.loadAll();
    c.watchDone = c.watchLoop().catch((e) => c.log.error('dbollo: watch loop stopped', e));
    if (c.options.refreshIntervalMs > 0) {
      c.refreshTimer = setInterval(() => void c.periodicRefresh(), c.options.refreshIntervalMs);
      c.refreshTimer.unref();
    }
    return c;
  }

  /** Stops watching and waits for queued listeners. Safe to call more than once. */
  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    this.stop.abort();
    for (const wake of this.sleepers) wake();
    if (this.refreshTimer) clearInterval(this.refreshTimer);
    await this.watchDone;
    this._connected = false;
    await this.dispatch;
  }

  /** Namespaces in priority order. */
  get namespaces(): readonly string[] {
    return this.options.namespaces;
  }

  /** Whether the change stream (or long polling) is currently working. */
  get connected(): boolean {
    return this._connected;
  }

  /** The transport in use right now. */
  get transport(): 'sse' | 'long-polling' | undefined {
    return this._transport;
  }

  // ---------------------------------------------------------------- getters

  /** A value from one namespace, or `defaultValue` when the key is missing. */
  get(namespace: string, key: string): string | undefined;
  get(namespace: string, key: string, defaultValue: string): string;
  get(namespace: string, key: string, defaultValue?: string): string | undefined {
    const s = this.snaps.get(namespace);
    if (!s || !Object.prototype.hasOwnProperty.call(s.configurations, key)) return defaultValue;
    return s.configurations[key];
  }

  /** Looks a key up in every properties namespace in the configured order; the first one that has it wins. */
  getProperty(key: string): string | undefined;
  getProperty(key: string, defaultValue: string): string;
  getProperty(key: string, defaultValue?: string): string | undefined {
    for (const ns of this.options.namespaces) {
      const s = this.snaps.get(ns);
      if (s && isProperties(s) && Object.prototype.hasOwnProperty.call(s.configurations, key)) return s.configurations[key];
    }
    return defaultValue;
  }

  /** An integer value; `defaultValue` when missing or not an integer. */
  getInt(namespace: string, key: string, defaultValue = 0): number {
    const v = this.get(namespace, key);
    if (v === undefined) return defaultValue;
    const t = v.trim();
    if (/^[+-]?\d+$/.test(t)) return Number.parseInt(t, 10);
    this.log.warn(`dbollo: ${namespace}/${key}=${JSON.stringify(v)} is not an integer, using ${defaultValue}`);
    return defaultValue;
  }

  /** A numeric value; `defaultValue` when missing or not a number. */
  getNumber(namespace: string, key: string, defaultValue = 0): number {
    const v = this.get(namespace, key);
    if (v === undefined) return defaultValue;
    const t = v.trim();
    const n = t === '' ? Number.NaN : Number(t);
    if (!Number.isNaN(n)) return n;
    this.log.warn(`dbollo: ${namespace}/${key}=${JSON.stringify(v)} is not a number, using ${defaultValue}`);
    return defaultValue;
  }

  /** `true` / `false` (case-insensitive); anything else gives `defaultValue`. */
  getBoolean(namespace: string, key: string, defaultValue = false): boolean {
    const v = this.get(namespace, key);
    if (v === undefined) return defaultValue;
    const t = v.trim().toLowerCase();
    if (t === 'true') return true;
    if (t === 'false') return false;
    this.log.warn(`dbollo: ${namespace}/${key}=${JSON.stringify(v)} is not a boolean, using ${defaultValue}`);
    return defaultValue;
  }

  /**
   * The original text of a namespace: the body of json, yaml and text
   * namespaces, or the items rendered as a `.properties` file.
   */
  getContent(namespace: string): string | undefined {
    const s = this.snaps.get(namespace);
    if (!s) return undefined;
    if (!isProperties(s)) return s.configurations[CONTENT_KEY];
    return Object.entries(s.configurations)
      .map(([k, v]) => `${escapeProperty(k, true)} = ${escapeProperty(v, false)}\n`)
      .join('');
  }

  /** The parsed body of a json or yaml namespace (YAML needs the `yaml` package or `parseYaml`). */
  getDocument<T = unknown>(namespace: string): T | undefined {
    const s = this.snaps.get(namespace);
    return s ? (parseDocument(s, this.yaml) as T) : undefined;
  }

  /** Flat keys of one namespace; json and yaml are expanded to `a.b.c` and `list[0]`. */
  flatten(namespace: string): Record<string, string> {
    const s = this.snaps.get(namespace);
    return s ? flatten(s, this.yaml) : {};
  }

  /**
   * Every properties, json and yaml namespace merged into flat keys; for a
   * key in several namespaces the one configured first wins. Text namespaces are left out.
   */
  asObject(): Record<string, string> {
    const out: Record<string, string> = {};
    for (const ns of [...this.options.namespaces].reverse()) {
      const s = this.snaps.get(ns);
      if (s && s.format !== 'text') Object.assign(out, flatten(s, this.yaml));
    }
    return out;
  }

  /** Everything known about a namespace (frozen). */
  getSnapshot(namespace: string): ConfigSnapshot | undefined {
    return this.snaps.get(namespace);
  }

  // -------------------------------------------------------------- listeners

  /**
   * Registers a listener for the given namespaces, or for all when none are
   * given. Returns a function that removes it.
   *
   * Listeners run one at a time, in order; one that throws or rejects does not affect the others.
   */
  onChange(listener: ChangeListener, namespaces?: string | string[]): () => void {
    if (typeof listener !== 'function') throw new TypeError('dbollo: listener must be a function');
    const reg: Registration = { listener, namespaces: new Set(list(namespaces)) };
    this.listeners = [...this.listeners, reg];
    return () => {
      this.listeners = this.listeners.filter((r) => r !== reg);
    };
  }

  /** Removes every registration of a listener. */
  offChange(listener: ChangeListener): void {
    this.listeners = this.listeners.filter((r) => r.listener !== listener);
  }

  /**
   * Change events as an async iterator; it ends when the client is closed or
   * the loop breaks.
   *
   * ```ts
   * for await (const e of client.changes('application')) { ... }
   * ```
   */
  changes(namespaces?: string | string[]): AsyncIterableIterator<ConfigChangeEvent> {
    const queue: ConfigChangeEvent[] = [];
    let wake: (() => void) | undefined;
    let done = this.closed;
    const off = this.onChange((e) => {
      queue.push(e);
      wake?.();
    }, namespaces);
    const onStop = () => {
      done = true;
      wake?.();
    };
    this.stop.signal.addEventListener('abort', onStop, { once: true });
    const finish = () => {
      done = true;
      off();
      this.stop.signal.removeEventListener('abort', onStop);
    };
    const it: AsyncIterableIterator<ConfigChangeEvent> = {
      next: async () => {
        while (queue.length === 0 && !done) {
          await new Promise<void>((r) => (wake = r));
          wake = undefined;
        }
        if (queue.length > 0) return { value: queue.shift()!, done: false };
        finish();
        return { value: undefined, done: true };
      },
      return: async () => {
        finish();
        queue.length = 0;
        return { value: undefined, done: true };
      },
      [Symbol.asyncIterator]() {
        return it;
      },
    };
    return it;
  }

  // ---------------------------------------------------------------- control

  /**
   * Re-fetches every namespace now and applies any change. Normally not
   * needed: pushes arrive within milliseconds.
   */
  async refresh(): Promise<void> {
    const failed: string[] = [];
    for (const ns of this.options.namespaces) {
      try {
        await this.refreshNamespace(ns);
      } catch (e) {
        failed.push(`${ns}: ${describe(e)}`);
      }
    }
    if (failed.length) throw new DbolloError(`dbollo: refresh failed for ${failed.join('; ')}`);
  }

  // -------------------------------------------------------------- internals

  private async loadAll(): Promise<void> {
    const failures: string[] = [];
    await Promise.all(
      this.options.namespaces.map(async (ns) => {
        try {
          const s = await this.fetchNamespace(ns, false);
          this.snaps.set(ns, s!);
        } catch (e) {
          const cached = await this.readCache(ns);
          if (!cached) {
            failures.push(`${ns}: ${describe(e)}${this.cache.enabled ? ' (no local cache)' : ' (cache disabled)'}`);
            return;
          }
          const what = e instanceof HttpStatusError && e.status === 401 ? 'server refused the client token' : 'server unavailable';
          this.log.warn(`dbollo: ${what} for ${ns}, using cached v${cached.version}: ${describe(e)}`);
          this.snaps.set(ns, cached);
        }
      }),
    );
    if (failures.length) {
      const o = this.options;
      throw new DbolloError(`dbollo: cannot load ${o.app}/${o.env}/${o.cluster} ${failures.join('; ')}`);
    }
  }

  private async readCache(ns: string): Promise<ConfigSnapshot | undefined> {
    if (!this.cache.enabled) return undefined;
    try {
      return await this.cache.read(ns);
    } catch {
      return undefined;
    }
  }

  private clientQuery(): URLSearchParams {
    const o = this.options;
    const q = new URLSearchParams({ instance: o.instanceId });
    if (o.ip) q.set('ip', o.ip);
    if (o.labels.length) q.set('labels', o.labels.join(','));
    if (o.tag) q.set('tag', o.tag);
    return q;
  }

  private watchQuery(): string {
    const o = this.options;
    const q = this.clientQuery();
    q.set('app', o.app);
    q.set('env', o.env);
    q.set('cluster', o.cluster);
    q.set('ns', o.namespaces.map((ns) => `${ns}:${this.snaps.get(ns)?.releaseId ?? 0}`).join(','));
    return q.toString();
  }

  private headers(extra?: Record<string, string>): Record<string, string> {
    const h: Record<string, string> = { 'User-Agent': `dbollo-node/${VERSION}`, ...extra };
    if (this.options.token) h.Authorization = `Bearer ${this.options.token}`;
    return h;
  }

  /**
   * Starts a GET. The returned signal aborts the request when the client is
   * closed; `headerTimeoutMs` limits the wait for response headers.
   */
  private async open(
    path: string,
    headerTimeoutMs: number,
    extra?: Record<string, string>,
  ): Promise<{ res: Response; ctl: AbortController; dispose: () => void }> {
    if (this.closed) throw new ClosedError('closed');
    const ctl = new AbortController();
    const onStop = () => ctl.abort(new ClosedError('closed'));
    this.stop.signal.addEventListener('abort', onStop, { once: true });
    let timedOut = false;
    const timer = setTimeout(() => {
      timedOut = true;
      ctl.abort(new HeaderTimeoutError(`no response within ${headerTimeoutMs} ms`));
    }, headerTimeoutMs);
    const dispose = () => {
      clearTimeout(timer);
      this.stop.signal.removeEventListener('abort', onStop);
    };
    try {
      const res = await this.fetchFn(this.options.server + path, {
        method: 'GET',
        headers: this.headers(extra),
        signal: ctl.signal,
        redirect: 'follow',
      });
      clearTimeout(timer);
      const warning = res.headers.get(AUTH_WARNING_HEADER);
      if (warning && !this.authWarned) {
        this.authWarned = true;
        this.log.warn(
          `dbollo: app ${this.options.app} served this client without a valid token (${warning}). ` +
            'Set the token option to a client token from the console (app settings > access tokens) before the app switches to enforce',
        );
      }
      return { res, ctl, dispose };
    } catch (e) {
      dispose();
      if (timedOut) throw new HeaderTimeoutError(`no response within ${headerTimeoutMs} ms`);
      if (this.closed) throw new ClosedError('closed');
      throw e;
    }
  }

  /** Reads a whole body, still bounded by `timeoutMs`. */
  private async readBody(res: Response, ctl: AbortController, timeoutMs: number): Promise<string> {
    const timer = setTimeout(() => ctl.abort(new HeaderTimeoutError('response body timed out')), timeoutMs);
    try {
      return await res.text();
    } finally {
      clearTimeout(timer);
    }
  }

  /**
   * Fetches one namespace. With `conditional`, sends the last ETag and
   * returns undefined on 304. Writes the local cache on success.
   */
  private async fetchNamespace(ns: string, conditional: boolean): Promise<ConfigSnapshot | undefined> {
    const o = this.options;
    const path =
      `/v1/configs/${encodeURIComponent(o.app)}/${encodeURIComponent(o.env)}/` +
      `${encodeURIComponent(o.cluster)}/${encodeURIComponent(ns)}?${this.clientQuery()}`;
    const extra: Record<string, string> = {};
    const etag = this.etags.get(ns);
    if (conditional && etag) extra['If-None-Match'] = etag;
    const { res, ctl, dispose } = await this.open(path, o.requestTimeoutMs, extra);
    let body: string;
    try {
      body = await this.readBody(res, ctl, o.requestTimeoutMs);
    } finally {
      dispose();
    }
    if (res.status === 304) return undefined;
    if (res.status !== 200) throw new HttpStatusError(res.status, errorMessage(body));
    const m: unknown = JSON.parse(body);
    if (!m || typeof m !== 'object' || Array.isArray(m)) throw new DbolloError('dbollo: unexpected response');
    const r = m as Record<string, unknown>;
    const s = makeSnapshot({
      namespace: ns,
      format: typeof r.format === 'string' && r.format ? r.format : 'properties',
      releaseId: num(r.releaseId),
      version: num(r.version),
      gray: r.gray === true,
      configurations: strings(r.configurations),
      redacted: Array.isArray(r.redacted) ? r.redacted.map(String) : [],
      fromCache: false,
    });
    const tag = res.headers.get('etag');
    if (tag) this.etags.set(ns, tag);
    if (s.redacted.length) {
      this.log.warn(`dbollo: ${ns} withheld secret keys ${s.redacted.join(', ')}; configure a client token to read them`);
    }
    try {
      await this.cache.write(s);
    } catch (e) {
      this.log.warn(`dbollo: cannot write cache for ${ns}: ${describe(e)}`);
    }
    return s;
  }

  /** Fetch and apply under one lock so an older response never overwrites a newer one. */
  /**
   * Fetches and applies a namespace. With `want` (the release a change
   * notification named), an answer that is still the release this client
   * has is not accepted: it came from a replica that has not heard of the
   * release yet, and BehindError is thrown instead.
   */
  private refreshNamespace(ns: string, want = 0): Promise<void> {
    return this.refreshLock.run(async () => {
      const s = await this.fetchNamespace(ns, true);
      const cur = this.snaps.get(ns);
      if (want && cur && cur.releaseId !== want && (s ? s.releaseId === cur.releaseId : true)) {
        throw new BehindError(ns, want);
      }
      if (s) {
        this.apply(s);
      } else {
        if (cur?.fromCache) this.snaps.set(ns, makeSnapshot({ ...cur, fromCache: false }));
      }
    });
  }

  private async periodicRefresh(): Promise<void> {
    for (const ns of this.options.namespaces) {
      if (this.closed) return;
      try {
        await this.refreshNamespace(ns);
      } catch (e) {
        if (!this.closed) this.log.debug(`dbollo: periodic refresh of ${ns} failed: ${describe(e)}`);
      }
    }
  }

  private apply(s: ConfigSnapshot): void {
    const old = this.snaps.get(s.namespace);
    this.snaps.set(s.namespace, s);
    if (old && old.releaseId === s.releaseId && sameConfig(old.configurations, s.configurations)) return;
    const ev = makeEvent(s, diff(old?.configurations ?? {}, s.configurations));
    this.log.info(
      `dbollo: ${s.namespace} updated to v${s.version} (release ${s.releaseId}${s.gray ? ', gray' : ''}), ` +
        `${ev.changes.length} key(s) changed`,
    );
    for (const reg of this.listeners) {
      if (reg.namespaces.size && !reg.namespaces.has(s.namespace)) continue;
      this.dispatch = this.dispatch.then(async () => {
        try {
          await reg.listener(ev);
        } catch (e) {
          this.log.error(`dbollo: change listener failed for ${ev.namespace}`, e);
        }
      });
    }
  }

  /** Resolves after `ms`, or right away once the client is closed. */
  private sleep(ms: number): Promise<void> {
    if (this.closed) return Promise.resolve();
    return new Promise((resolve) => {
      const done = () => {
        clearTimeout(t);
        this.sleepers.delete(done);
        resolve();
      };
      const t = setTimeout(done, ms);
      this.sleepers.add(done);
    });
  }

  // ------------------------------------------------------------------ watch

  private async watchLoop(): Promise<void> {
    let backoff = MIN_BACKOFF_MS;
    let sseBlockedUntil = 0;
    let brokenStreams = 0;
    while (!this.closed) {
      let mode: 'sse' | 'long-polling' =
        this.options.transport === 'auto' ? (Date.now() < sseBlockedUntil ? 'long-polling' : 'sse') : this.options.transport;
      this._transport = mode;
      try {
        if (mode === 'sse') {
          const received = await this.watchSse();
          this._connected = false;
          if (this.closed) return;
          if (!received) throw new Error(NO_DATA);
          brokenStreams = 0;
          backoff = MIN_BACKOFF_MS;
          this.log.debug('dbollo: event stream ended; reconnecting');
          await this.sleep(jitter(MIN_BACKOFF_MS));
        } else {
          await this.longPollOnce();
          backoff = MIN_BACKOFF_MS;
        }
      } catch (e) {
        this._connected = false;
        if (this.closed) return;
        const unusable = e instanceof SseUnusableError;
        const broken =
          mode === 'sse' && (unusable || e instanceof HeaderTimeoutError || (e instanceof Error && e.message === NO_DATA));
        if (this.options.transport === 'auto' && broken) {
          brokenStreams++;
          if (unusable || brokenStreams >= BROKEN_STREAMS_BEFORE_FALLBACK) {
            brokenStreams = 0;
            sseBlockedUntil = Date.now() + this.options.sseRetryAfterMs;
            this.log.warn(
              `dbollo: event stream unusable (${describe(e)}); using long polling for ${this.options.sseRetryAfterMs / 1000}s`,
            );
            mode = 'long-polling';
            continue;
          }
        }
        const msg = `dbollo: ${mode} watch failed: ${describe(e)}; retrying in ${backoff / 1000}s`;
        if (e instanceof HttpStatusError && e.status === 401) this.log.error(msg);
        else this.log.warn(msg);
        await this.sleep(jitter(backoff));
        backoff = Math.min(backoff * 2, this.options.maxBackoffMs);
      }
    }
  }

  /** Returns whether any data (including heartbeats) arrived before the stream ended. */
  private async watchSse(): Promise<boolean> {
    const o = this.options;
    const { res, ctl, dispose } = await this.open(`/v1/watch?${this.watchQuery()}`, o.requestTimeoutMs, {
      Accept: 'text/event-stream',
      'Cache-Control': 'no-cache',
    });
    let idle: NodeJS.Timeout | undefined;
    try {
      if (res.status !== 200) {
        const body = await this.readBody(res, ctl, o.requestTimeoutMs).catch(() => '');
        if ([404, 405, 406, 501].includes(res.status)) throw new SseUnusableError(`HTTP ${res.status}`);
        throw new HttpStatusError(res.status, errorMessage(body));
      }
      const ct = (res.headers.get('content-type') ?? '').toLowerCase().trim();
      if (!ct.startsWith('text/event-stream')) {
        await res.body?.cancel().catch(() => undefined);
        throw new SseUnusableError(`unexpected content type ${ct}`);
      }
      if (!res.body) return false;
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let idleFired = false;
      const arm = () => {
        clearTimeout(idle);
        idle = setTimeout(() => {
          idleFired = true;
          ctl.abort(new Error('idle'));
        }, o.sseIdleTimeoutMs);
      };
      arm();
      let anyData = false;
      let buf = '';
      let event: string | undefined;
      let data: string[] = [];
      for (;;) {
        let chunk: Awaited<ReturnType<typeof reader.read>>;
        try {
          chunk = await reader.read();
        } catch (e) {
          if (this.closed) return true;
          if (idleFired) throw new Error(`no data on the event stream for ${o.sseIdleTimeoutMs / 1000}s`);
          throw e;
        }
        if (chunk.done) return anyData;
        arm();
        if (!anyData) {
          anyData = true;
          this._connected = true;
        }
        buf += decoder.decode(chunk.value, { stream: true });
        let nl: number;
        while ((nl = buf.search(/\r\n|\r|\n/)) >= 0) {
          const line = buf.slice(0, nl);
          buf = buf.slice(nl + (buf.startsWith('\r\n', nl) ? 2 : 1));
          if (line === '') {
            if (event === 'change' && data.length) await this.handleNotifications(data.join('\n'));
            event = undefined;
            data = [];
            continue;
          }
          if (line.startsWith(':')) continue;
          const i = line.indexOf(':');
          const field = i < 0 ? line : line.slice(0, i);
          let value = i < 0 ? '' : line.slice(i + 1);
          if (value.startsWith(' ')) value = value.slice(1);
          if (field === 'event') event = value;
          else if (field === 'data') data.push(value);
        }
      }
    } finally {
      clearTimeout(idle);
      dispose();
      ctl.abort();
    }
  }

  private async longPollOnce(): Promise<void> {
    const o = this.options;
    const secs = Math.max(1, Math.trunc(o.longPollTimeoutMs / 1000));
    const timeout = o.longPollTimeoutMs + 15_000;
    const { res, ctl, dispose } = await this.open(`/v1/notifications?${this.watchQuery()}&timeout=${secs}`, timeout);
    let body: string;
    try {
      body = await this.readBody(res, ctl, timeout);
    } finally {
      dispose();
    }
    if (res.status === 304) {
      this._connected = true;
      return;
    }
    if (res.status !== 200) throw new HttpStatusError(res.status, errorMessage(body));
    this._connected = true;
    await this.handleNotifications(body);
  }

  /**
   * Re-fetches the namespaces a notification names. A fetch that fails, or
   * that a replica not yet aware of the release answers with the release
   * this client already has, is retried twice after a short wait; then the
   * error is re-thrown so the stream reconnects and the server, which then
   * sees the older release id again, sends the notification again.
   */
  private async handleNotifications(text: string): Promise<void> {
    let v: unknown;
    try {
      v = JSON.parse(text);
    } catch (e) {
      this.log.warn(`dbollo: ignoring malformed notification: ${describe(e)}`);
      return;
    }
    if (!Array.isArray(v)) return;
    const wanted = new Map<string, number>();
    for (const item of v) {
      if (item && typeof item === 'object' && (item as { namespace?: unknown }).namespace != null) {
        const ns = String((item as { namespace: unknown }).namespace);
        if (this.options.namespaces.includes(ns)) wanted.set(ns, num((item as { releaseId?: unknown }).releaseId));
      }
    }
    for (const [ns, want] of wanted) {
      for (let attempt = 1; ; attempt++) {
        try {
          await this.refreshNamespace(ns, want);
          break;
        } catch (e) {
          if (this.closed || attempt >= REFETCH_TRIES) throw e;
          this.log.debug(`dbollo: refetch ${ns} failed (try ${attempt} of ${REFETCH_TRIES}): ${describe(e)}`);
          await this.sleep(jitter(REFETCH_WAIT_MS * 2 ** (attempt - 1)));
        }
      }
    }
  }
}

function sameConfig(a: Readonly<Record<string, string>>, b: Readonly<Record<string, string>>): boolean {
  const ka = Object.keys(a);
  if (ka.length !== Object.keys(b).length) return false;
  return ka.every((k) => Object.prototype.hasOwnProperty.call(b, k) && a[k] === b[k]);
}

function escapeProperty(s: string, key: boolean): string {
  let out = '';
  for (let i = 0; i < s.length; i++) {
    const c = s[i]!;
    if (c === '\\') out += '\\\\';
    else if (c === '\n') out += '\\n';
    else if (c === '\r') out += '\\r';
    else if (c === '\t') out += '\\t';
    else if ('=:#!'.includes(c)) out += key ? `\\${c}` : c;
    else if (c === ' ') out += key || i === 0 ? '\\ ' : ' ';
    else out += c;
  }
  return out;
}
