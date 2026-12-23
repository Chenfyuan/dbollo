import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import type { AddressInfo, Socket } from 'node:net';

interface Release {
  id: number;
  version: number;
  format: string;
  cfg: Record<string, string>;
}

export interface Seen {
  path: string;
  query: URLSearchParams;
  authorization: string | undefined;
  ifNoneMatch: string | undefined;
  userAgent: string | undefined;
}

/** A tiny in-process stand-in for the Dbollo client API, for unit tests. */
export class FakeDbollo {
  readonly releases = new Map<string, Release>();
  readonly requests: Seen[] = [];
  notModified = 0;
  watchCalls = 0;
  pollCalls = 0;
  sseEnabled = true;
  forcedStatus = 0;
  forcedBody = '';
  /** Config fetches still to answer with the previous release, like a replica that has not heard of the new one. */
  behind = 0;
  private readonly previous = new Map<string, Release>();
  private ids = 100;
  private readonly streams = new Set<ServerResponse>();
  private readonly pollers = new Set<() => void>();
  private readonly sockets = new Set<Socket>();
  private server!: Server;
  url = '';

  static async start(): Promise<FakeDbollo> {
    const f = new FakeDbollo();
    f.server = createServer((req, res) => f.handle(req, res));
    f.server.on('connection', (s) => {
      f.sockets.add(s);
      s.on('close', () => f.sockets.delete(s));
    });
    await new Promise<void>((r) => f.server.listen(0, '127.0.0.1', r));
    f.url = `http://127.0.0.1:${(f.server.address() as AddressInfo).port}`;
    return f;
  }

  publish(ns: string, cfg: Record<string, string>, format = 'properties'): number {
    const old = this.releases.get(ns);
    if (old) this.previous.set(ns, old);
    const r: Release = { id: ++this.ids, version: old ? old.version + 1 : 1, format, cfg: { ...cfg } };
    this.releases.set(ns, r);
    const evt = `event: change\ndata: ${JSON.stringify([note(ns, r)])}\n\n`;
    for (const s of this.streams) s.write(evt);
    for (const wake of [...this.pollers]) wake();
    return r.id;
  }

  dropStreams(): void {
    for (const s of this.streams) s.socket?.destroy();
    this.streams.clear();
  }

  get openStreams(): number {
    return this.streams.size;
  }

  async close(): Promise<void> {
    this.dropStreams();
    for (const wake of [...this.pollers]) wake();
    for (const s of this.sockets) s.destroy();
    await new Promise<void>((r) => this.server.close(() => r()));
  }

  private send(res: ServerResponse, status: number, body: string, headers: Record<string, string> = {}): void {
    res.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8', ...headers });
    res.end(status === 304 ? undefined : body);
  }

  private known(q: URLSearchParams): Map<string, number> {
    const out = new Map<string, number>();
    for (const part of (q.get('ns') ?? '').split(',')) {
      if (!part) continue;
      const i = part.lastIndexOf(':');
      out.set(part.slice(0, i), Number(part.slice(i + 1)));
    }
    return out;
  }

  private changed(known: Map<string, number>): object[] {
    const out: object[] = [];
    for (const [ns, rid] of known) {
      const r = this.releases.get(ns);
      if (r && r.id !== rid) out.push(note(ns, r));
    }
    return out;
  }

  private handle(req: IncomingMessage, res: ServerResponse): void {
    const u = new URL(req.url ?? '/', 'http://x');
    this.requests.push({
      path: u.pathname,
      query: u.searchParams,
      authorization: req.headers.authorization,
      ifNoneMatch: req.headers['if-none-match'],
      userAgent: req.headers['user-agent'],
    });
    if (u.pathname.startsWith('/v1/configs/')) this.configs(req, res, u.pathname);
    else if (u.pathname === '/v1/watch') this.watch(res, u.searchParams);
    else if (u.pathname === '/v1/notifications') this.notifications(res, u.searchParams);
    else this.send(res, 404, '404 page not found');
  }

  private forced(res: ServerResponse): boolean {
    if (!this.forcedStatus) return false;
    this.send(res, this.forcedStatus, this.forcedBody);
    return true;
  }

  private configs(req: IncomingMessage, res: ServerResponse, path: string): void {
    if (this.forced(res)) return;
    const ns = decodeURIComponent(path.slice(path.lastIndexOf('/') + 1));
    let r = this.releases.get(ns);
    if (!r) return this.send(res, 404, '{"error":"namespace not found"}');
    if (this.behind > 0 && this.previous.has(ns)) {
      this.behind--;
      r = this.previous.get(ns)!;
    }
    const etag = `"${r.id}"`;
    if (req.headers['if-none-match'] === etag) {
      this.notModified++;
      return this.send(res, 304, '', { ETag: etag });
    }
    const body = { namespace: ns, format: r.format, releaseId: r.id, version: r.version, gray: false, configurations: r.cfg };
    this.send(res, 200, JSON.stringify(body), { ETag: etag });
  }

  private watch(res: ServerResponse, q: URLSearchParams): void {
    this.watchCalls++;
    if (this.forced(res)) return;
    if (!this.sseEnabled) return this.send(res, 404, '404 page not found');
    res.writeHead(200, { 'Content-Type': 'text/event-stream' });
    let first = 'retry: 3000\n\n';
    const ch = this.changed(this.known(q));
    if (ch.length) first += `event: change\ndata: ${JSON.stringify(ch)}\n\n`;
    res.write(first);
    this.streams.add(res);
    res.on('close', () => this.streams.delete(res));
  }

  private notifications(res: ServerResponse, q: URLSearchParams): void {
    this.pollCalls++;
    if (this.forced(res)) return;
    const known = this.known(q);
    const finish = () => {
      clearTimeout(t);
      this.pollers.delete(finish);
      const ch = this.changed(known);
      if (ch.length) this.send(res, 200, JSON.stringify(ch));
      else this.send(res, 304, '');
    };
    const t = setTimeout(finish, 1500);
    this.pollers.add(finish);
    if (this.changed(known).length) finish();
  }
}

function note(ns: string, r: Release) {
  return { namespace: ns, releaseId: r.id, version: r.version, gray: false };
}
