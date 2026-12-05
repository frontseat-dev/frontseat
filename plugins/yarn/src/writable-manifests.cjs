const fs = require("node:fs");
const path = require("node:path");
const { spawnSync } = require("node:child_process");

const [count, ...parameters] = process.argv.slice(1);
const manifests = parameters.slice(0, Number(count));
const [command, ...args] = parameters.slice(Number(count));
const scratch = fs.mkdtempSync(".frontseat-yarn-");
try {
    manifests.forEach((manifest, index) => {
        const writable = path.join(scratch, String(index));
        fs.writeFileSync(writable, fs.readFileSync(manifest));
        fs.renameSync(writable, manifest);
    });
} finally {
    fs.rmSync(scratch, { recursive: true, force: true });
}

const run = spawnSync(command, args, { stdio: "inherit" });
if (run.error) throw run.error;
if (run.signal) process.kill(process.pid, run.signal);
process.exit(run.status);
