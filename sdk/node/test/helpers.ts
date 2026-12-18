import type { ConfigChangeEvent, DbolloClient } from '../src/index.js';

export const WAIT = 5000;

export const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

export async function until(cond: () => boolean, what: string, timeoutMs = WAIT): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (cond()) return;
    await sleep(20);
  }
  throw new Error(`timed out waiting for ${what}`);
}

/** Collects change events; `next()` waits for the next one or gives undefined after the timeout. */
export class Events {
  private readonly queue: ConfigChangeEvent[] = [];
  private wake: (() => void) | undefined;

  constructor(client: DbolloClient, namespaces?: string | string[]) {
    client.onChange((e) => {
      this.queue.push(e);
      this.wake?.();
    }, namespaces);
  }

  async next(timeoutMs = WAIT): Promise<ConfigChangeEvent | undefined> {
    const deadline = Date.now() + timeoutMs;
    while (this.queue.length === 0) {
      const left = deadline - Date.now();
      if (left <= 0) return undefined;
      await new Promise<void>((r) => {
        const t = setTimeout(r, left);
        this.wake = () => {
          clearTimeout(t);
          r();
        };
      });
      this.wake = undefined;
    }
    return this.queue.shift();
  }
}

export const quietLogger = { debug() {}, info() {}, warn() {}, error() {} };
