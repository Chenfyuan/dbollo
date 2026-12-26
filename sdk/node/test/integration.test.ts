import assert from 'node:assert/strict';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, before, describe, test } from 'node:test';
import { DbolloClient, DbolloError, type DbolloOptions } from '../src/index.js';
import { DbolloTestServer, serverBinary } from './dbollo-test-server.js';
import { Events, quietLogger, sleep, until } from './helpers.js';

const WAIT = 10_000;
const bin = serverBinary();

describe('against a real Dbollo server', { skip: bin.skip }, () => {
  let server: DbolloTestServer;
  let tmp: string;

  before(async () => {
    tmp = await mkdtemp(join(tmpdir(), 'dbollo-node-it-'));
    server = await DbolloTestServer.start(bin.path!, join(tmp, 'server'));
    // "shop" lets tokenless clients in (they get everything but secrets);
    // new apps enforce client auth by default, see the client auth tests
    await server.createApp('shop', 'off');
    await server.setItem('shop', 'DEV', 'application', 'greeting', 'hello');
    await server.setItem('shop', 'DEV', 'application', 'pool.size', '8');
    await server.setItem('shop', 'DEV', 'application', 'db.password', 's3cret', true);
    await server.publish('shop', 'DEV', 'application');
    await server.createNamespace('shop', 'rules', 'yaml');
    await server.setText('shop', 'DEV', 'rules', 'limits:\n  qps: 100\n');
    await server.publish('shop', 'DEV', 'rules');
    await server.createNamespace('shop', 'flags', 'json');
    await server.setText('shop', 'DEV', 'flags', '{"newCheckout": true}');
    await server.publish('shop', 'DEV', 'flags');
  });

  after(async () => {
    await server?.stop();
    if (tmp) await rm(tmp, { recursive: true, force: true });
  });

  function opts(cache: string | undefined, extra: Partial<DbolloOptions> = {}): DbolloOptions {
    return {
      server: server.url,
      app: 'shop',
      env: 'DEV',
      namespaces: ['application', 'rules', 'flags'],
      cacheDir: cache,
      maxBackoffMs: 500,
      logger: quietLogger,
      ...extra,
    };
  }

  const report = (msg: string) => console.log(`[it] ${msg}`);

  test('gray release by label reaches only matching instances', async () => {
    const token = await server.createClientToken('shop');
    const canary = await DbolloClient.start(opts(join(tmp, 'c1'), { token, labels: ['canary'], instanceId: 'canary-1' }));
    const stable = await DbolloClient.start(opts(join(tmp, 'c2'), { instanceId: 'stable-1' }));
    try {
      assert.equal(canary.get('application', 'greeting'), 'hello');
      assert.equal(canary.get('application', 'db.password'), 's3cret', 'token unlocks secrets');
      assert.equal(stable.get('application', 'db.password'), undefined, 'no token, secret withheld');
      assert.deepEqual(stable.getSnapshot('application')?.redacted, ['db.password']);
      assert.equal(canary.getContent('rules'), 'limits:\n  qps: 100\n');
      assert.equal(canary.getContent('flags'), '{"newCheckout": true}');
      assert.deepEqual(canary.flatten('rules'), { 'limits.qps': '100' });
      assert.equal(canary.asObject().newCheckout, 'true');
      assert.deepEqual(canary.getDocument('flags'), { newCheckout: true });

      const canaryEvents = new Events(canary);
      const stableEvents = new Events(stable);
      await until(() => canary.connected && stable.connected, 'both connected', WAIT);
      assert.equal(canary.transport, 'sse');

      await server.setItem('shop', 'DEV', 'application', 'greeting', 'hi');
      const start = performance.now();
      await server.publishGrayToLabels('shop', 'DEV', 'application', 'canary');
      const e = await canaryEvents.next(WAIT);
      const ms = performance.now() - start;
      assert.ok(e, 'canary got the gray release');
      report(`node: gray publish -> canary callback: ${ms.toFixed(1)} ms`);
      assert.ok(e.gray);
      assert.deepEqual(e.changes.map((c) => [c.key, c.type, c.oldValue, c.newValue]), [['greeting', 'modified', 'hello', 'hi']]);
      assert.equal(canary.get('application', 'greeting'), 'hi');
      assert.equal(await stableEvents.next(500), undefined, 'stable instance is outside the gray rule');
      assert.equal(stable.get('application', 'greeting'), 'hello');

      await server.promoteGray('shop', 'DEV', 'application');
      const promoted = await stableEvents.next(WAIT);
      assert.ok(promoted, 'promotion reaches everyone');
      assert.equal(stable.get('application', 'greeting'), 'hi');
      assert.equal(promoted.gray, false);
      const canaryPromoted = await canaryEvents.next(WAIT);
      assert.ok(canaryPromoted, 'canary moves from the gray release to the main one');
      assert.deepEqual(canaryPromoted.changes, [], 'same values, new release');

      await server.setText('shop', 'DEV', 'rules', 'limits:\n  qps: 300\n');
      await server.publish('shop', 'DEV', 'rules');
      await until(() => stable.getContent('rules') === 'limits:\n  qps: 300\n', 'yaml update', WAIT);
      assert.deepEqual(stable.flatten('rules'), { 'limits.qps': '300' });
    } finally {
      await canary.close();
      await stable.close();
    }
  });

  test('push latency', async () => {
    const c = await DbolloClient.start(opts(undefined, { namespaces: ['application'] }));
    try {
      const events = new Events(c);
      await until(() => c.connected, 'connected', WAIT);
      const samples: number[] = [];
      for (let i = 0; i < 20; i++) {
        await server.setItem('shop', 'DEV', 'application', 'latency.probe', String(i));
        const start = performance.now();
        await server.publish('shop', 'DEV', 'application');
        const e = await events.next(WAIT);
        assert.ok(e?.isChanged('latency.probe'));
        samples.push(performance.now() - start);
      }
      samples.sort((a, b) => a - b);
      const median = (samples[9]! + samples[10]!) / 2;
      report(
        `node: publish -> callback over ${samples.length} releases: median ${median.toFixed(1)} ms, ` +
          `max ${samples[samples.length - 1]!.toFixed(1)} ms`,
      );
      assert.ok(median < 500);
    } finally {
      await c.close();
    }
  });

  test('long polling works against the real server', async () => {
    const c = await DbolloClient.start(
      opts(undefined, { namespaces: ['application'], transport: 'long-polling', longPollTimeoutMs: 2000 }),
    );
    try {
      const events = new Events(c);
      await until(() => c.connected, 'polling', WAIT);
      await sleep(300);
      await server.setItem('shop', 'DEV', 'application', 'pool.size', '16');
      await server.publish('shop', 'DEV', 'application');
      const e = await events.next(WAIT);
      assert.ok(e?.isChanged('pool.size'));
      assert.equal(c.getInt('application', 'pool.size'), 16);
    } finally {
      await c.close();
    }
  });

  test('async iterator against the real server', async () => {
    const c = await DbolloClient.start(opts(undefined, { namespaces: ['application'] }));
    try {
      const it = c.changes();
      const next = it.next();
      await until(() => c.connected, 'connected', WAIT);
      await server.setItem('shop', 'DEV', 'application', 'greeting', 'iterated');
      await server.publish('shop', 'DEV', 'application');
      const r = await next;
      assert.equal(r.done, false);
      assert.ok(r.value?.isChanged('greeting'));
      assert.equal(c.get('application', 'greeting'), 'iterated');
      await it.return?.();
    } finally {
      await c.close();
    }
  });

  test('new apps require a client token by default', async () => {
    await server.createApp('locked'); // the server's default: enforce
    await server.setItem('locked', 'DEV', 'application', 'k', 'v');
    await server.setItem('locked', 'DEV', 'application', 'pw', 's3cret', true);
    await server.publish('locked', 'DEV', 'application');
    await assert.rejects(
      DbolloClient.start({ server: server.url, app: 'locked', env: 'DEV', logger: quietLogger }),
      (e: unknown) => e instanceof DbolloError && /HTTP 401/.test(e.message) && /访问令牌/.test(e.message),
    );
    const token = await server.createClientToken('locked');
    for (const transport of ['sse', 'long-polling'] as const) {
      const c = await DbolloClient.start({ server: server.url, app: 'locked', env: 'DEV', token, transport, longPollTimeoutMs: 1000, logger: quietLogger });
      try {
        assert.equal(c.get('application', 'pw'), 's3cret');
        await until(() => c.connected, `${transport} connected with a token`, WAIT);
        await server.setItem('locked', 'DEV', 'application', 'k', `v-${transport}`);
        await server.publish('locked', 'DEV', 'application');
        await until(() => c.get('application', 'k') === `v-${transport}`, `${transport} push`, WAIT);
      } finally {
        await c.close();
      }
    }
  });

  test('follows a release tag and its moves', async () => {
    await server.createApp('tagged', 'off');
    await server.setItem('tagged', 'DEV', 'application', 'model', 'small');
    const v1 = await server.publish('tagged', 'DEV', 'application');
    await server.setItem('tagged', 'DEV', 'application', 'model', 'large');
    const v2 = await server.publish('tagged', 'DEV', 'application');
    await server.setTag('tagged', 'DEV', 'application', 'stable', v1);
    const tagged = await DbolloClient.start({ server: server.url, app: 'tagged', env: 'DEV', tag: 'stable', logger: quietLogger });
    const plain = await DbolloClient.start({ server: server.url, app: 'tagged', env: 'DEV', logger: quietLogger });
    try {
      assert.equal(tagged.get('application', 'model'), 'small');
      assert.equal(plain.get('application', 'model'), 'large');
      await until(() => tagged.connected, 'connected', WAIT);
      // moving the tag pushes the new release to tagged clients only
      await server.setTag('tagged', 'DEV', 'application', 'stable', v2);
      await until(() => tagged.get('application', 'model') === 'large', 'tag move delivered', WAIT);
    } finally {
      await tagged.close();
      await plain.close();
    }
  });

  test('warn mode serves tokenless clients and logs once', async () => {
    await server.createApp('watched', 'warn');
    await server.setItem('watched', 'DEV', 'application', 'k', 'v');
    await server.publish('watched', 'DEV', 'application');
    const warnings: string[] = [];
    const logger = { ...quietLogger, warn: (m: string) => void warnings.push(m) };
    const c = await DbolloClient.start({ server: server.url, app: 'watched', env: 'DEV', logger });
    try {
      assert.equal(c.get('application', 'k'), 'v');
      await until(() => c.connected, 'connected', WAIT);
      await c.refresh();
    } finally {
      await c.close();
    }
    assert.equal(warnings.filter((m) => m.includes('without a valid token')).length, 1, warnings.join('\n'));
    await server.setClientAuth('watched', 'enforce');
    await assert.rejects(
      DbolloClient.start({ server: server.url, app: 'watched', env: 'DEV', logger: quietLogger }),
      (e: unknown) => e instanceof DbolloError && /HTTP 401/.test(e.message),
    );
  });

  test('survives a server outage, starts from cache and resyncs', async () => {
    const cache = join(tmp, 'outage-cache');
    const running = await DbolloClient.start(opts(cache));
    try {
      const events = new Events(running);
      await until(() => running.connected, 'connected', WAIT);
      const before = running.get('application', 'greeting');

      await server.stop();
      await until(() => !running.connected, 'noticed the outage', WAIT);
      assert.equal(running.get('application', 'greeting'), before, 'values stay readable');

      // a fresh application instance starts while the server is down
      const cold = await DbolloClient.start(opts(cache));
      try {
        assert.equal(cold.getSnapshot('application')?.fromCache, true);
        assert.equal(cold.get('application', 'greeting'), before);
        assert.equal(cold.getContent('flags'), '{"newCheckout": true}');
      } finally {
        await cold.close();
      }

      await server.restart();
      await until(() => running.connected, 'reconnected after restart', 15_000);
      await server.setItem('shop', 'DEV', 'application', 'greeting', 'back');
      await server.publish('shop', 'DEV', 'application');
      await until(() => running.get('application', 'greeting') === 'back', 'update after restart', WAIT);
      assert.ok(await events.next(5000));
    } finally {
      await running.close();
      if (!server.running) await server.restart();
    }
  });
});
