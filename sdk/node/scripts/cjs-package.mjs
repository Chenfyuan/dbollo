// Marks dist/cjs as CommonJS so Node loads it with require() while the
// package itself is "type": "module".
import { writeFileSync } from 'node:fs';
writeFileSync(new URL('../dist/cjs/package.json', import.meta.url), '{\n  "type": "commonjs"\n}\n');
