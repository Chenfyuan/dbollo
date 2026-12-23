import assert from 'node:assert/strict';
import { mkdir, mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, test } from 'node:test';
import { DbolloClient, DbolloError, resolveOptions, type DbolloOptions } from '../src/index.js';
import { FakeDbollo } from './fake-server.js';
import { Events, quietLogger, sleep, until } from './helpers.js';

let fake: FakeDbollo;
let tmp: string;
let clients: DbolloClient[];

beforeEach(async () => {
  fake = await FakeDbollo.start();
  fake.publish('application', { greeting: 'hello', 'server.port': '8080', 'feature.on': 'true' });
  fake.publish('shared', { 'timeout.ms': '250', greeting: 'shared-hello' });
  fake.publish('rules', { content: 'limits:\n  qps: 100\n' }, 'yaml');
  tmp = await mkdtemp(join(tmpdir(), 'dbollo-node-'));
  clients = [];
});

afterEach(async () => {
  await Promise.all(clients.map((c) => c.close()));
  await fake.close();
  await rm(tmp, { recursive: true, force: true });
});

async function start(namespaces: string[], extra: Partial<DbolloOptions> = {}): Promise<DbolloClient> {
  const c = await DbolloClient.start({
    server: fake.url,
    app: 'shop',
    env: 'DEV',
    namespaces,
    instanceId: 'unit-1',
    cacheDir: join(tmp, 'cache'),
    maxBackoffMs: 200,
    logger: quietLogger,
    ...extra,
  });
  clients.push(c);
  return c;
}

test('loads namespaces with identity and token', async () => {
  const c = await start(['application', 'shared', 'rules'], { token: 'dbk_test', labels: ['canary', 'blue'], ip: '10.0.0.7' });

  assert.equal(c.get('application', 'greeting'), 'hello');
  assert.equal(c.getInt('application', 'server.port'), 8080);
  assert.equal(c.getBoolean('application', 'feature.on'), true);
  assert.equal(c.getNumber('shared', 'timeout.ms'), 250);
  assert.equal(c.getInt('application', 'missing', 7), 7);
  assert.equal(c.getInt('application', 'greeting', 3), 3, 'non-numeric falls back to the default');
  assert.equal(c.get('application', 'missing', 'dflt'), 'dflt');
  assert.equal(c.get('application', 'missing'), undefined);
  // the first properties namespace wins; yaml namespaces are not searched
  assert.equal(c.getProperty('greeting'), 'hello');
  assert.equal(c.getProperty('timeout.ms'), '250');
  assert.equal(c.getProperty('nope', 'x'), 'x');
  assert.equal(c.getContent('rules'), 'limits:\n  qps: 100\n');
  assert.equal(c.getSnapshot('rules')?.format, 'yaml');
  assert.equal(c.getSnapshot('application')?.fromCache, false);
  assert.equal(c.getSnapshot('unknown'), undefined);
  assert.ok(Object.isFrozen(c.getSnapshot('application')?.configurations));

  const first = fake.requests.find((r) => r.path === '/v1/configs/shop/DEV/default/application');
  assert.ok(first);
  assert.equal(first.authorization, 'Bearer dbk_test');
  assert.match(first.userAgent ?? '', /^dbollo-node\//);
  assert.equal(first.query.get('instance'), 'unit-1');
  assert.equal(first.query.get('labels'), 'canary,blue');
  assert.equal(first.query.get('ip'), '10.0.0.7');
});

test('SSE change updates values and notifies listeners', async () => {
  const c = await start(['application', 'rules']);
  c.onChange(() => {
    throw new Error('a broken listener must not stop the others');
  });
  c.onChange(async () => {
    await Promise.reject(new Error('nor a rejected one'));
  });
  const events = new Events(c);
  const rulesOnly = new Events(c, 'rules');
  await until(() => c.connected, 'stream connected');
  assert.equal(c.transport, 'sse');

  const rid = fake.publish('application', { 'server.port': '9090', greeting: 'hello', 'new.key': 'x' });

  const e = await events.next();
  assert.ok(e, 'change event');
  assert.equal(e.namespace, 'application');
  assert.equal(e.releaseId, rid);
  assert.deepEqual(
    e.changes.map((x) => ({ ...x })),
    [
      { key: 'feature.on', type: 'deleted', oldValue: 'true', newValue: undefined },
      { key: 'new.key', type: 'added', oldValue: undefined, newValue: 'x' },
      { key: 'server.port', type: 'modified', oldValue: '8080', newValue: '9090' },
    ],
  );
  assert.ok(e.isChanged('server.port') && !e.isChanged('greeting'));
  assert.deepEqual(e.changedKeys, ['feature.on', 'new.key', 'server.port']);
  assert.equal(e.getChange('new.key')?.newValue, 'x');
  assert.equal(c.get('application', 'server.port'), '9090');
  assert.equal(await rulesOnly.next(200), undefined, 'namespace filter');

  fake.publish('rules', { content: 'limits:\n  qps: 200\n' }, 'yaml');
  const r = await rulesOnly.next();
  assert.ok(r);
  assert.deepEqual(r.changes.map((x) => ({ ...x })), [
    { key: 'content', type: 'modified', oldValue: 'limits:\n  qps: 100\n', newValue: 'limits:\n  qps: 200\n' },
  ]);
  assert.equal(c.getContent('rules'), 'limits:\n  qps: 200\n');
});

test('unsubscribe, offChange and the async iterator', async () => {
  const c = await start(['application']);
  const seen: string[] = [];
  const off = c.onChange((e) => void seen.push(e.namespace), 'application');
  const removed = () => seen.push('removed');
  c.onChange(removed);
  c.offChange(removed);
  const other = new Events(c);
  const it = c.changes('application');
  const nextFromIterator = it.next();
  await until(() => c.connected, 'connected');

  fake.publish('application', { greeting: 'one' });
  assert.ok(await other.next());
  await until(() => seen.length === 1, 'listener');
  const fromIt = await nextFromIterator;
  assert.equal(fromIt.done, false);
  assert.equal(fromIt.value?.namespace, 'application');

  off();
  fake.publish('application', { greeting: 'two' });
  assert.ok(await other.next());
  await sleep(100);
  assert.deepEqual(seen, ['application']);

  const pending = it.next();
  await c.close();
  const r = await pending;
  // the second change was queued before close, so it may still come through; the iterator then ends
  if (!r.done) assert.equal((await it.next()).done, true);
});

test('falls back to long polling when SSE is unavailable', async () => {
  fake.sseEnabled = false;
  const c = await start(['application']);
  const events = new Events(c);
  await until(() => c.transport === 'long-polling' && c.connected, 'long polling');

  fake.publish('application', { greeting: 'polled' });

  assert.ok(await events.next());
  assert.equal(c.get('application', 'greeting'), 'polled');
  assert.ok(fake.requests.some((r) => r.path === '/v1/notifications' && r.query.has('timeout')));
});

test('long polling only never opens a stream', async () => {
  const c = await start(['application'], { transport: 'long-polling' });
  const events = new Events(c);
  await until(() => c.connected, 'polling');
  fake.publish('application', { greeting: 'lp' });
  assert.ok(await events.next());
  assert.equal(fake.watchCalls, 0);
});

test('reconnects and catches up on changes missed while disconnected', async () => {
  const c = await start(['application']);
  const events = new Events(c);
  await until(() => fake.openStreams === 1, 'stream open');

  fake.sseEnabled = false; // reconnects fail with 404 for a moment...
  fake.dropStreams();
  fake.publish('application', { greeting: 'missed' });
  // ...but auto mode moves to long polling, which still sees it
  assert.ok(await events.next(), 'change published while the stream was down');
  assert.equal(c.get('application', 'greeting'), 'missed');
});

test('stream resends known release ids on reconnect', async () => {
  const c = await start(['application'], { transport: 'sse' });
  const events = new Events(c);
  await until(() => fake.openStreams === 1, 'stream open');
  const known = c.getSnapshot('application')!.releaseId;

  fake.dropStreams();
  await until(() => fake.watchCalls >= 2, 'reconnect');
  const watches = fake.requests.filter((r) => r.path === '/v1/watch');
  assert.ok(watches.every((r) => r.query.get('ns') === `application:${known}`));
  await until(() => fake.openStreams === 1, 'stream open again');
  fake.publish('application', { greeting: 'after-reconnect' });
  assert.ok(await events.next());
});

for (const behind of [1, 5]) {
  test(`a fetch answered by a lagging replica does not stick (${behind} stale answers)`, async () => {
    const c = await start(['application'], { transport: 'sse', refreshIntervalMs: 0 });
    const events = new Events(c);
    await until(() => fake.openStreams === 1, 'stream open');
    fake.behind = behind;
    fake.publish('application', { greeting: 'new' });
    assert.ok(await events.next(), 'change applied');
    assert.equal(c.get('application', 'greeting'), 'new');
  });
}

test('a stream that goes silent is reconnected', async () => {
  const c = await start(['application'], { transport: 'sse', sseIdleTimeoutMs: 300 });
  await until(() => fake.watchCalls >= 3, 'idle reconnects', 4000);
  assert.ok(c.getSnapshot('application'));
});

test('refresh uses ETags and fires nothing when unchanged', async () => {
  const c = await start(['application'], { transport: 'long-polling' });
  const events = new Events(c);
  await c.refresh();
  await c.refresh();
  assert.equal(fake.notModified, 2);
  assert.ok(fake.requests.some((r) => r.ifNoneMatch));
  assert.equal(await events.next(200), undefined);
});

test('starts from the local cache when the server is down', async () => {
  const cache = join(tmp, 'cache');
  const first = await start(['application', 'rules']);
  assert.equal(first.get('application', 'greeting'), 'hello');
  await first.close();
  const f = join(cache, 'shop+DEV+default+application.json');
  if (process.platform !== 'win32') assert.equal((await stat(f)).mode & 0o777, 0o600);
  const onDisk = JSON.parse(await readFile(f, 'utf8'));
  assert.deepEqual(Object.keys(onDisk), ['namespace', 'format', 'releaseId', 'version', 'gray', 'configurations']);
  assert.equal(onDisk.namespace, 'application');
  assert.equal(onDisk.format, 'properties');

  await fake.close();
  const c = await start(['application', 'rules']);
  assert.equal(c.get('application', 'greeting'), 'hello');
  assert.equal(c.getContent('rules'), 'limits:\n  qps: 100\n');
  assert.equal(c.getSnapshot('application')?.fromCache, true);
  assert.equal(c.connected, false);
  // afterEach closes the fake again; make that a no-op
  fake = await FakeDbollo.start();
});

test('reads cache files written by the Go SDK', async () => {
  const cache = join(tmp, 'cache');
  await mkdir(cache);
  // exactly what server/sdk/dbollo writes (json.Marshal of Snapshot)
  await writeFile(
    join(cache, 'shop+DEV+default+legacy.json'),
    '{"namespace":"legacy","format":"properties","releaseId":42,"version":7,"gray":true,' +
      '"configurations":{"a":"1","msg":"\\u4f60\\u597d\\n\\"q\\""}}',
  );
  const c = await start(['legacy']);
  const s = c.getSnapshot('legacy')!;
  assert.ok(s.fromCache && s.releaseId === 42 && s.version === 7 && s.gray);
  assert.equal(s.configurations.msg, '你好\n"q"');
});

test('fails when neither server nor cache has the namespace', async () => {
  await assert.rejects(start(['nope']), (e: unknown) => {
    assert.ok(e instanceof DbolloError);
    assert.match(e.message, /nope: HTTP 404: namespace not found \(no local cache\)/);
    return true;
  });
});

test("reports the server's auth error", async () => {
  fake.forcedStatus = 401;
  fake.forcedBody = '{"error":"该应用要求客户端携带有效的 access token"}';
  await assert.rejects(start(['application'], { cacheDir: undefined }), (e: unknown) => {
    assert.ok(e instanceof DbolloError);
    assert.match(e.message, /HTTP 401: 该应用要求客户端携带有效的 access token/);
    assert.match(e.message, /\(cache disabled\)/);
    return true;
  });
});

test('renders properties namespaces as text', async () => {
  fake.publish('weird', { 'a key': 'v=1', b: ' lead' });
  const c = await start(['weird']);
  assert.equal(c.getContent('weird'), 'a\\ key = v=1\nb = \\ lead\n');
});

test('close is quick and idempotent, values stay readable', async () => {
  const c = await start(['application']);
  await until(() => c.connected, 'connected');
  const t = Date.now();
  await c.close();
  await c.close();
  assert.ok(Date.now() - t < 1000);
  assert.equal(c.connected, false);
  assert.equal(c.get('application', 'greeting'), 'hello');
});

test('close while long polling does not wait for the poll', async () => {
  const c = await start(['application'], { transport: 'long-polling' });
  await until(() => fake.pollCalls >= 1, 'poll started');
  const t = Date.now();
  await c.close();
  assert.ok(Date.now() - t < 500);
});

test('custom fetch is used', async () => {
  let calls = 0;
  const c = await start(['application'], {
    transport: 'long-polling',
    fetch: (input, init) => {
      calls++;
      return fetch(input, init);
    },
  });
  assert.equal(c.get('application', 'greeting'), 'hello');
  assert.ok(calls >= 1);
});

test('validates options', () => {
  const base = { server: 'http://x', app: 'a', env: 'b' };
  assert.throws(() => resolveOptions({ ...base, server: '' }), TypeError);
  assert.throws(() => resolveOptions({ ...base, server: 'dbollo:8080' }), TypeError);
  assert.throws(() => resolveOptions({ ...base, maxBackoffMs: 0 }), TypeError);
  assert.throws(() => resolveOptions({ ...base, transport: 'carrier-pigeon' as never }), TypeError);
  const o = resolveOptions({ ...base, server: 'http://x/', namespaces: ['application', ' rules ', 'application'] });
  assert.equal(o.server, 'http://x');
  assert.equal(o.cluster, 'default');
  assert.deepEqual(o.namespaces, ['application', 'rules']);
  assert.ok(o.instanceId);
  assert.equal(o.transport, 'auto');
  assert.equal(o.refreshIntervalMs, 300_000);
  assert.deepEqual(resolveOptions(base).namespaces, ['application']);
});
