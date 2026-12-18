// CommonJS version with a callback listener.
//
//   npm run build && DBOLLO_SERVER=http://127.0.0.1:8080 node examples/basic.cjs
const { DbolloClient } = require('dbollo');

async function main() {
  const client = await DbolloClient.start({
    server: process.env.DBOLLO_SERVER || 'http://127.0.0.1:8080',
    app: process.env.DBOLLO_APP || 'order-service',
    env: process.env.DBOLLO_ENV || 'DEV',
  });
  console.log('timeout =', client.get('application', 'order.timeout', '3s'));

  const off = client.onChange((e) => {
    console.log(e.namespace, 'changed:', e.changedKeys.join(', '));
  }, 'application');

  process.once('SIGINT', async () => {
    off();
    await client.close();
  });
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
