import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const webDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const tmpDir = path.join(webDir, '.tmp-test');
const tscEntry = path.join(webDir, 'node_modules', 'typescript', 'bin', 'tsc');

try {
  fs.rmSync(tmpDir, { recursive: true, force: true });
  execFileSync(process.execPath, [tscEntry, '-p', 'tsconfig.test.json'], {
    cwd: webDir,
    stdio: 'inherit',
  });
  execFileSync(process.execPath, ['--test', 'tests/utils.test.mjs'], {
    cwd: webDir,
    stdio: 'inherit',
  });
} catch (err) {
  if (err && typeof err === 'object' && 'status' in err && typeof err.status === 'number') {
    process.exitCode = err.status || 1;
  } else {
    console.error(err);
    process.exitCode = 1;
  }
} finally {
  fs.rmSync(tmpDir, { recursive: true, force: true });
}
