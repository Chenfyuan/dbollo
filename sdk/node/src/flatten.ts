import { CONTENT_KEY, DbolloError, type ConfigSnapshot } from './types.js';

export type YamlParser = (text: string) => unknown;

let defaultYaml: YamlParser | undefined;

/** Loads the optional `yaml` package once; returns whether it is available. */
export async function loadDefaultYaml(): Promise<boolean> {
  if (defaultYaml) return true;
  const name = 'yaml';
  try {
    const mod: any = await import(name);
    const parseAllDocuments = mod.parseAllDocuments ?? mod.default?.parseAllDocuments;
    if (typeof parseAllDocuments !== 'function') return false;
    defaultYaml = (text: string) => {
      const docs = parseAllDocuments(text);
      const list = Array.isArray(docs) ? docs : [docs];
      const out: unknown[] = [];
      for (const d of list) {
        if (d.errors?.length) throw new DbolloError(`dbollo: invalid YAML: ${d.errors[0].message}`);
        const v = d.toJS();
        if (v !== null && v !== undefined) out.push(v);
      }
      return { __documents: out };
    };
    return true;
  } catch {
    return false;
  }
}

function yamlDocuments(text: string, parser: YamlParser | undefined): unknown[] {
  if (parser) {
    const v = parser(text);
    return v === null || v === undefined ? [] : [v];
  }
  if (!defaultYaml) {
    throw new DbolloError('dbollo: YAML namespaces need the "yaml" package (npm install yaml) or the parseYaml option');
  }
  return (defaultYaml(text) as { __documents: unknown[] }).__documents;
}

/**
 * Parses the body of a json or yaml namespace. A YAML body with several
 * documents returns an array of them.
 */
export function parseDocument(s: ConfigSnapshot, parseYaml?: YamlParser): unknown {
  const body = s.configurations[CONTENT_KEY];
  if (body === undefined || body.trim() === '') return undefined;
  if (s.format === 'json') return JSON.parse(body);
  if (s.format === 'yaml' || s.format === 'yml') {
    const docs = yamlDocuments(body, parseYaml);
    if (docs.length === 0) return undefined;
    return docs.length === 1 ? docs[0] : docs;
  }
  throw new DbolloError(`dbollo: namespace ${s.namespace} is ${s.format}, not json or yaml`);
}

/**
 * Flat string keys of a namespace (`a.b.c`, `list[0]`), with the same rules
 * as the Java Spring Boot starter. properties namespaces are returned as
 * they are; text namespaces give an empty object.
 */
export function flatten(s: ConfigSnapshot, parseYaml?: YamlParser): Record<string, string> {
  if (s.format === 'properties') return { ...s.configurations };
  const body = s.configurations[CONTENT_KEY];
  const out: Record<string, string> = {};
  if (body === undefined || body.trim() === '') return out;
  if (s.format === 'json') {
    const root: unknown = JSON.parse(body);
    if (!isPlainObject(root)) throw new DbolloError('dbollo: a JSON namespace must hold an object at the top level');
    walk('', root, out);
  } else if (s.format === 'yaml' || s.format === 'yml') {
    // Later documents override earlier ones, as in Spring.
    for (const doc of yamlDocuments(body, parseYaml)) {
      if (!isPlainObject(doc)) throw new DbolloError('dbollo: a YAML namespace must hold a mapping at the top level');
      walk('', doc, out);
    }
  }
  return out;
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v) && !(v instanceof Date) && !(v instanceof Map);
}

function walk(path: string, node: unknown, out: Record<string, string>): void {
  if (node instanceof Map) {
    node = Object.fromEntries([...node.entries()].map(([k, v]) => [scalar(k), v]));
  }
  if (isPlainObject(node)) {
    const entries = Object.entries(node);
    if (entries.length === 0 && path) out[path] = '';
    for (const [k, v] of entries) walk(path ? `${path}.${k}` : k, v, out);
  } else if (Array.isArray(node)) {
    if (node.length === 0) out[path] = '';
    node.forEach((v, i) => walk(`${path}[${i}]`, v, out));
  } else {
    out[path] = scalar(node);
  }
}

function scalar(v: unknown): string {
  if (v === null || v === undefined) return '';
  if (v instanceof Date) return v.toISOString();
  return String(v);
}
