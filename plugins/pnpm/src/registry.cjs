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
// The macOS recorder mounts the action on NFS. Open pnpm's seeded SQLite
// index as immutable there, without WAL or shared-memory sidecars.
if (offline && process.platform === "darwin") args.push("--config.frozen-store=true");
// mise pins the CLI. Only the online install checks for a newer pnpm.
if (!offline && args[0] === "install") args.push("--config.update-notifier=false");
// pnpm delegates to its local tarball reader with the original SRI and
// registry identity. Only the fetch gets staged archives. The plugin
// excludes projects with workspace hooks from this path.
function lockedArchive() {
    const { join } = require("node:path");
    const dir = join(process.env.HOME, ".npm-archives");
    function archive(resolution) {
        return join(dir, Buffer.from(resolution.integrity.slice(7), "base64").toString("hex") + ".tgz");
    }
    module.exports.fetchers = [{
        canFetch(_, resolution) {
            return resolution.integrity?.startsWith("sha512-") && fs.existsSync(archive(resolution));
        },
        fetch(_, resolution) {
            return { delegate: { ...resolution, tarball: "file:" + archive(resolution) } };
        },
    }];
}
if (!offline && process.env.HOME && fs.existsSync(require("node:path").join(process.env.HOME, ".npm-archives"))) {
    const hook = require("node:path").join(process.env.HOME, "locked-archives.cjs");
    fs.writeFileSync(hook, 'const fs = require("node:fs"); (' + lockedArchive.toString() + ')();', { flag: "wx" });
    const index = args.indexOf("--ignore-pnpmfile");
    if (index < 0) throw Error("Archive fetch requires an isolated pnpmfile");
    // Name the same trusted module explicitly so pnpm never discovers
    // a default project pnpmfile. The global registration owns the module.
    args.splice(index, 1, "--config.global-pnpmfile=" + hook, "--config.pnpmfile=" + hook);
}
// The macOS recorder can give identical executables the same file identity.
// pnpm's standalone binary switches to dlx when macOS names it pnpx.
// Use the pinned distribution's entry module with the staged Node instead.
function command() {
    if (process.platform === "darwin") {
        const path = require("node:path");
        for (const dir of process.env.PATH.split(path.delimiter)) {
            if (!fs.existsSync(path.join(dir, "pnpm"))) continue;
            const entry = path.join(dir, "dist/pnpm.mjs");
            if (fs.existsSync(entry)) return [process.execPath, entry];
            break;
        }
    }
    return ["pnpm"];
}
const [program, ...prefix] = command();
const ran = spawnSync(program, [...prefix, ...args, "--config.registry=" + url.href], { stdio: "inherit" });
if (ran.error) throw ran.error;
if (ran.signal) process.kill(process.pid, ran.signal);
if (ran.status !== 0) process.exit(ran.status);
if (!offline) {
    fs.mkdirSync(cache, { recursive: true });
    fs.writeFileSync(file, url.href, { flag: "wx" });
}
