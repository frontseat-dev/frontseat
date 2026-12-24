// pnpm keys its verification metadata by registry. Only fetch is told
// the mirror, so keep its URL beside the metadata for offline installs.
const fs = require("node:fs");
const { spawnSync } = require("node:child_process");
const args = process.argv.slice(1);
const offline = args.includes("--offline");
const cache = args[args.indexOf("--cache-dir") + 1];
const file = cache + "/frontseat-registry";
const value = offline
    ? fs.readFileSync(file, "utf8")
    : process.env.PNPM_CONFIG_REGISTRY ?? process.env.npm_config_registry ?? "https://registry.npmjs.org/";

// Never print or persist credentials from worker configuration.
let url;
try {
    url = new URL(value);
} catch {
    // The parser's error can contain the input.
}
if (!url || !["https:", "http:"].includes(url.protocol) || url.username || url.password ||
    !/^https?:\/\//i.test(value) || /[?#\s\\]/.test(value)) {
    throw new Error("pnpm requires an HTTP(S) registry without credentials, query or fragment");
}
// mise pins the CLI. Only the online install checks for a newer pnpm.
if (!offline && args[0] === "install") args.push("--config.update-notifier=false");
const ran = spawnSync("pnpm", [...args, "--config.registry=" + url.href], { stdio: "inherit" });
if (ran.error) throw ran.error;
if (ran.signal) process.kill(process.pid, ran.signal);
if (ran.status !== 0) process.exit(ran.status);
if (!offline) {
    fs.mkdirSync(cache, { recursive: true });
    fs.writeFileSync(file, url.href, { flag: "wx" });
}
