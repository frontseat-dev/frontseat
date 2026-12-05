import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const [mode, ...projects] = process.argv.slice(1);
let scratch;
try {
  for (const [index, entry] of projects.entries()) {
    const checking = mode === '--noEmit';
    const incremental = checking && entry.startsWith('1');
    const project = checking ? entry.slice(1) : entry;
    const argumentsForProject = ['--project', project];
    if (checking) {
      argumentsForProject.push(mode, '--emitDeclarationOnly', 'false');
      if (incremental) {
        scratch ??= mkdtempSync(join(tmpdir(), 'typescript-'));
        argumentsForProject.push('--tsBuildInfoFile', join(scratch, index + '.tsbuildinfo'));
      }
    }
    const result = spawnSync('node_modules/.bin/tsc', argumentsForProject, { stdio: 'inherit' });
    if (result.error) throw result.error;
    if (result.status !== 0) {
      process.exitCode = result.status ?? 1;
      break;
    }
  }
} finally {
  if (scratch) rmSync(scratch, { recursive: true, force: true });
}
