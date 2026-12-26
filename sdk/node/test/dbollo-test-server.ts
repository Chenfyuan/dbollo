import { spawn, type ChildProcess } from 'node:child_process';
import { accessSync, constants, mkdirSync, openSync, closeSync, readFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { join, resolve } from 'node:path';

/**
 * Runs a real Dbollo server binary for integration tests and drives it
 * through its management API. The binary comes from DBOLLO_SERVER_BINARY;
 * the tests are skipped without it, unless DBOLLO_IT_REQUIRED=1.
 */
export function serverBinary(): { path?: string; skip?: string } {
  const p = process.env.DBOLLO_SERVER_BINARY ?? '';
  try {
    if (p) {
      accessSync(p, constants.X_OK);
      return { path: resolve(p) };
    }
  } catch {
    // fall through
  }
  const msg =
    'dbollo server binary not found; build it with `cd server && go build -o ../bin/dbollo ./cmd/dbollo` ' +
    'and set DBOLLO_SERVER_BINARY=<path>';
  if (['1', 'true'].includes(process.env.DBOLLO_IT_REQUIRED ?? '')) throw new Error(msg);
  return { skip: msg };
}

async function freePort(): Promise<number> {
  return new Promise((res, rej) => {
    const s = createServer();
    s.once('error', rej);
    s.listen(0, '127.0.0.1', () => {
      const port = (s.address() as { port: number }).port;
      s.close(() => res(port));
    });
  });
}

const seg = encodeURIComponent;

export class DbolloTestServer {
  proc: ChildProcess | undefined;
  private cookie = '';

  private constructor(
    readonly binary: string,
    readonly dataDir: string,
    readonly port: number,
  ) {}

  static async start(binary: string, dataDir: string): Promise<DbolloTestServer> {
    const s = new DbolloTestServer(binary, dataDir, await freePort());
    await s.start();
    return s;
  }

  get url(): string {
    return `http://127.0.0.1:${this.port}`;
  }

  get running(): boolean {
    return !!this.proc && this.proc.exitCode === null && this.proc.signalCode === null;
  }

  async start(): Promise<void> {
    mkdirSync(this.dataDir, { recursive: true });
    const logPath = join(this.dataDir, 'server.log');
    const log = openSync(logPath, 'a');
    this.proc = spawn(this.binary, ['-addr', `127.0.0.1:${this.port}`, '-data', this.dataDir], {
      stdio: ['ignore', log, log],
      env: { ...process.env, DBOLLO_ADMIN_PASSWORD: 'admin123' },
    });
    closeSync(log);
    const deadline = Date.now() + 15_000;
    for (;;) {
      try {
        const r = await fetch(`${this.url}/healthz`, { signal: AbortSignal.timeout(2000) });
        if (r.status === 200) break;
      } catch {
        // not up yet
      }
      if (!this.running) throw new Error(`dbollo server exited: ${readFileSync(logPath, 'utf8')}`);
      if (Date.now() > deadline) throw new Error('dbollo server did not start');
      await new Promise((r) => setTimeout(r, 50));
    }
    await this.call('POST', '/api/login', { username: 'admin', password: 'admin123' });
  }

  async stop(): Promise<void> {
    const p = this.proc;
    if (!p || !this.running) return;
    const exited = new Promise((r) => p.once('exit', r));
    p.kill('SIGTERM');
    const t = setTimeout(() => p.kill('SIGKILL'), 5000);
    await exited;
    clearTimeout(t);
  }

  async restart(): Promise<void> {
    await this.stop();
    await this.start();
  }

  async call(method: string, path: string, body?: unknown): Promise<any> {
    const r = await fetch(this.url + path, {
      method,
      headers: { 'Content-Type': 'application/json', ...(this.cookie ? { Cookie: this.cookie } : {}) },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(10_000),
    });
    const setCookie = r.headers.getSetCookie?.() ?? [];
    if (setCookie.length) this.cookie = setCookie.map((c) => c.split(';')[0]).join('; ');
    const text = await r.text();
    if (!r.ok) throw new Error(`${method} ${path} -> HTTP ${r.status}: ${text}`);
    return text.trim() ? JSON.parse(text) : undefined;
  }

  private ns(app: string, env: string, ns: string): string {
    return `/api/apps/${seg(app)}/envs/${seg(env)}/clusters/default/namespaces/${seg(ns)}`;
  }

  /** clientAuth: off, warn or enforce; leave it out for the server's default (enforce). */
  createApp(app: string, clientAuth?: 'off' | 'warn' | 'enforce') {
    return this.call('POST', '/api/apps', clientAuth ? { id: app, name: app, clientAuthMode: clientAuth } : { id: app, name: app });
  }

  setClientAuth(app: string, mode: 'off' | 'warn' | 'enforce') {
    return this.call('PUT', `/api/apps/${seg(app)}`, { name: app, clientAuthMode: mode });
  }

  createNamespace(app: string, ns: string, format: string) {
    return this.call('POST', `/api/apps/${seg(app)}/namespaces`, { name: ns, format });
  }

  setItem(app: string, env: string, ns: string, key: string, value: string, secret = false) {
    return this.call('PUT', `${this.ns(app, env, ns)}/items/${seg(key)}`, secret ? { value, secret: true } : { value });
  }

  setText(app: string, env: string, ns: string, text: string) {
    return this.call('PUT', `${this.ns(app, env, ns)}/text`, { text });
  }

  async publish(app: string, env: string, ns: string): Promise<number> {
    return releaseId(await this.call('POST', `${this.ns(app, env, ns)}/publish`, { title: 'test' }));
  }

  async publishGrayToLabels(app: string, env: string, ns: string, ...labels: string[]): Promise<number> {
    const gray = { labels, ips: [], percent: 0 };
    return releaseId(await this.call('POST', `${this.ns(app, env, ns)}/publish`, { title: 'gray', gray }));
  }

  async setTag(app: string, env: string, ns: string, tag: string, releaseId: number): Promise<void> {
    await this.call('PUT', `${this.ns(app, env, ns)}/tags/${encodeURIComponent(tag)}`, { releaseId });
  }

  async promoteGray(app: string, env: string, ns: string): Promise<number> {
    return releaseId(await this.call('POST', `${this.ns(app, env, ns)}/gray/promote`));
  }

  async createClientToken(app: string): Promise<string> {
    const t = await this.call('POST', `/api/apps/${seg(app)}/tokens`, { name: `it-${process.hrtime.bigint()}`, scope: 'client' });
    return t.token;
  }
}

function releaseId(res: any): number {
  if (res && typeof res === 'object') {
    if (res.release && typeof res.release.id === 'number') return res.release.id;
    if (typeof res.id === 'number') return res.id;
  }
  throw new Error(`no release in ${JSON.stringify(res)}`);
}
