import type { ChangeType, ConfigChange, ConfigChangeEvent, ConfigSnapshot } from './types.js';

export function makeSnapshot(s: ConfigSnapshot): ConfigSnapshot {
  const sorted: Record<string, string> = Object.create(null);
  for (const k of Object.keys(s.configurations).sort()) sorted[k] = s.configurations[k]!;
  return Object.freeze({
    namespace: s.namespace,
    format: s.format || 'properties',
    releaseId: s.releaseId,
    version: s.version,
    gray: s.gray,
    configurations: Object.freeze(sorted),
    redacted: Object.freeze([...s.redacted]),
    fromCache: s.fromCache,
  });
}

export function isProperties(s: ConfigSnapshot): boolean {
  return s.format === 'properties';
}

const has = (o: Readonly<Record<string, string>>, k: string) => Object.prototype.hasOwnProperty.call(o, k);

/** Key-by-key differences between two configurations, sorted by key. */
export function diff(a: Readonly<Record<string, string>>, b: Readonly<Record<string, string>>): ConfigChange[] {
  const keys = [...new Set([...Object.keys(a), ...Object.keys(b)])].sort();
  const out: ConfigChange[] = [];
  for (const key of keys) {
    const inA = has(a, key);
    const inB = has(b, key);
    let type: ChangeType | undefined;
    if (!inA) type = 'added';
    else if (!inB) type = 'deleted';
    else if (a[key] !== b[key]) type = 'modified';
    if (type) {
      out.push(Object.freeze({ key, type, oldValue: inA ? a[key] : undefined, newValue: inB ? b[key] : undefined }));
    }
  }
  return out;
}

export function makeEvent(s: ConfigSnapshot, changes: ConfigChange[]): ConfigChangeEvent {
  const frozen = Object.freeze(changes);
  const keys = Object.freeze(changes.map((c) => c.key));
  return Object.freeze({
    namespace: s.namespace,
    releaseId: s.releaseId,
    version: s.version,
    gray: s.gray,
    changes: frozen,
    changedKeys: keys,
    isChanged: (key: string) => keys.includes(key),
    getChange: (key: string) => frozen.find((c) => c.key === key),
  });
}
