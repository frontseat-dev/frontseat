// Collect what the installed Playwright reads, including JSON and tsconfig
// resolution. A preload sees the reads of the CLI and its Node children.
import { spawnSync } from 'node:child_process';
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, relative, resolve } from 'node:path';

const [output, up, cli, ...args] = process.argv.slice(1);
const root = resolve(up);
if (!process.allowedNodeEnvironmentFlags.has('--permission-audit')) {
    throw Error('Nested Playwright suites require Node with --permission-audit. Update the Node pin in mise.');
}

function recordReads() {
    const { channel } = require('node:diagnostics_channel');
    const { writeFileSync } = require('node:fs');
    const { join, resolve } = require('node:path');
    const { threadId } = require('node:worker_threads');
    const paths = new Set();
    channel('node:permission-model:fs').subscribe(({ permission, resource }) => {
        if (permission === 'FileSystemRead' && typeof resource === 'string') {
            paths.add(resolve(resource));
        }
    });
    process.on('exit', () => {
        writeFileSync(join(__dirname, process.pid + '-' + threadId + '.json'), JSON.stringify([...paths]));
    });
}

const directory = mkdtempSync(join(tmpdir(), 'playwright-imports-'));
try {
    const preload = join(directory, 'reads.cjs');
    writeFileSync(preload, '(' + recordReads.toString() + ')();');
    const child = spawnSync(cli, args, {
        stdio: 'inherit',
        env: {
            ...process.env,
            CI: 'true',
            NODE_OPTIONS: [process.env.NODE_OPTIONS, '--permission-audit', '--require=' + JSON.stringify(preload)].join(' '),
        },
    });
    if (child.error) throw child.error;
    if (child.status !== 0) {
        process.exitCode = child.status ?? 1;
    } else {
        const files = new Set();
        const reports = readdirSync(directory).filter(name => name.endsWith('.json'));
        if (!reports.length) throw Error('Node produced no Playwright discovery data');
        for (const report of reports) {
            for (const file of JSON.parse(readFileSync(join(directory, report), 'utf8'))) {
                const name = relative(root, file);
                if (!relative(process.cwd(), file).startsWith('../') || name === '..' || name.startsWith('../')) continue;
                if (name.split('/').some(part => ['node_modules', '.frontseat', '.git'].includes(part))) continue;
                // Resolution probes several candidate paths before choosing one.
                if (statSync(file, { throwIfNoEntry: false })?.isFile()) files.add(name);
            }
        }
        writeFileSync(output, JSON.stringify([...files].sort()));
    }
} finally {
    rmSync(directory, { recursive: true, force: true });
}
