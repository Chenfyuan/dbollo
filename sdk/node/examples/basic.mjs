// Reads a few values and prints every change until Ctrl+C.
//
//   npm run build && DBOLLO_SERVER=http://127.0.0.1:8080 node examples/basic.mjs
//
// Start the server with `dbollo -demo` to get the order-service sample app.
import { homedir } from 'node:os';
import { join } from 'node:path';
import { DbolloClient } from 'dbollo';

const client = await DbolloClient.start({
  server: process.env.DBOLLO_SERVER ?? 'http://127.0.0.1:8080',
  app: process.env.DBOLLO_APP ?? 'order-service',
  env: process.env.DBOLLO_ENV ?? 'DEV',
  namespaces: (process.env.DBOLLO_NAMESPACES ?? 'application').split(','),
  token: process.env.DBOLLO_TOKEN,
  cacheDir: join(homedir(), '.dbollo', 'cache'),
});

for (const ns of client.namespaces) {
  const s = client.getSnapshot(ns);
  console.log(`${ns} v${s.version} (${s.format}${s.fromCache ? ', from cache' : ''})`);
  for (const [k, v] of Object.entries(client.flatten(ns))) console.log(`  ${k} = ${v}`);
}

process.once('SIGINT', () => void client.close());

console.log('watching for changes, Ctrl+C to stop');
for await (const e of client.changes()) {
  for (const c of e.changes) console.log(`${e.namespace}: ${c.type} ${c.key}: ${c.oldValue} -> ${c.newValue}`);
}
