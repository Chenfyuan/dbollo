import { chmod, mkdir, readFile, rename, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { ConfigSnapshot } from './types.js';
import { makeSnapshot } from './snapshot.js';

/**
 * Last known config per namespace, one JSON file each. The file name and
 * layout match the Go, Java and Python SDKs (`app+env+cluster+ns.json` with
 * fields namespace, format, releaseId, version, gray, configurations), so
 * all SDKs can share a cache directory.
 */
export class LocalCache {
  private readonly prefix: string;

  constructor(readonly dir: string | undefined, app: string, env: string, cluster: string) {
    this.prefix = `${app}+${env}+${cluster}+`;
  }

  get enabled(): boolean {
    return this.dir !== undefined;
  }

  path(ns: string): string {
    if (this.dir === undefined) throw new Error('cache disabled');
    return join(this.dir, (this.prefix + ns + '.json').replace(/[/\\]/g, '_'));
  }

  async write(s: ConfigSnapshot): Promise<void> {
    if (this.dir === undefined) return;
    await mkdir(this.dir, { recursive: true, mode: 0o700 });
    const body = JSON.stringify({
      namespace: s.namespace,
      format: s.format,
      releaseId: s.releaseId,
      version: s.version,
      gray: s.gray,
      configurations: s.configurations,
    });
    const target = this.path(s.namespace);
    const tmp = `${target}.${process.pid}.tmp`;
    await writeFile(tmp, body, { encoding: 'utf8', mode: 0o600 });
    await chmod(tmp, 0o600).catch(() => undefined);
    await rename(tmp, target);
  }

  async read(ns: string): Promise<ConfigSnapshot> {
    const m: unknown = JSON.parse(await readFile(this.path(ns), 'utf8'));
    if (m === null || typeof m !== 'object' || Array.isArray(m)) throw new Error('cache file does not hold an object');
    const o = m as Record<string, unknown>;
    return makeSnapshot({
      namespace: ns,
      format: typeof o.format === 'string' ? o.format : 'properties',
      releaseId: num(o.releaseId),
      version: num(o.version),
      gray: o.gray === true,
      configurations: strings(o.configurations),
      redacted: [],
      fromCache: true,
    });
  }
}

export function num(v: unknown): number {
  return typeof v === 'number' && Number.isFinite(v) ? Math.trunc(v) : 0;
}

export function strings(v: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  if (v && typeof v === 'object' && !Array.isArray(v)) {
    for (const [k, val] of Object.entries(v as Record<string, unknown>)) {
      out[k] = val === null || val === undefined ? '' : String(val);
    }
  }
  return out;
}
