import assert from 'node:assert/strict';
import { test } from 'node:test';
import YAML from 'yaml';
import { DbolloError, flatten, parseDocument, type ConfigSnapshot } from '../src/index.js';
import { loadDefaultYaml } from '../src/flatten.js';

function snap(format: string, body: string): ConfigSnapshot {
  return { namespace: 'ns', format, releaseId: 1, version: 1, gray: false, configurations: { content: body }, redacted: [], fromCache: false };
}

test('JSON is flattened like Spring', () => {
  const s = snap('json', '{"a":{"b":1,"c":[true,null,{"d":"x"}],"e":{},"f":[]},"g":1.5}');
  assert.deepEqual(flatten(s), {
    'a.b': '1',
    'a.c[0]': 'true',
    'a.c[1]': '',
    'a.c[2].d': 'x',
    'a.e': '',
    'a.f': '',
    g: '1.5',
  });
  assert.equal((parseDocument(s) as { a: { b: number } }).a.b, 1);
});

test('JSON must be an object', () => {
  assert.throws(() => flatten(snap('json', '[1,2]')), DbolloError);
});

test('YAML is flattened and later documents win', async () => {
  assert.ok(await loadDefaultYaml());
  const s = snap('yaml', 'limits:\n  qps: 100\n  enabled: true\nhosts: [a, b]\n---\nlimits:\n  qps: 300\n');
  assert.deepEqual(flatten(s), { 'limits.qps': '300', 'limits.enabled': 'true', 'hosts[0]': 'a', 'hosts[1]': 'b' });
  assert.deepEqual(parseDocument(s), [{ limits: { qps: 100, enabled: true }, hosts: ['a', 'b'] }, { limits: { qps: 300 } }]);
});

test('a custom YAML parser is used', () => {
  const s = snap('yaml', 'a:\n  b: 2\n');
  let used = false;
  const parse = (t: string) => {
    used = true;
    return YAML.parse(t);
  };
  assert.deepEqual(flatten(s, parse), { 'a.b': '2' });
  assert.ok(used);
});

test('properties and text', () => {
  assert.deepEqual(flatten({ ...snap('properties', ''), configurations: { a: '1' } }), { a: '1' });
  assert.deepEqual(flatten(snap('text', 'hello')), {});
  assert.deepEqual(flatten(snap('json', '  ')), {});
  assert.throws(() => parseDocument(snap('text', 'hello')), DbolloError);
});
