// Run as CommonJS whatever NODE_OPTIONS says (--input-type=commonjs).
// Runs the npm that comes with this Node, the one the action's PATH runs
// (mise's npm runs it too), and fails where the cache npm left is short of
// an archive npm itself says it installs here. npm skips an optional dependency
// it could not bring and succeeds: a download that failed would leave a
// cache every offline install after it reads without the package.
const { dirname, join } = require("node:path");
const { spawnSync } = require("node:child_process");

const npm = join(dirname(dirname(process.execPath)), "lib", "node_modules", "npm");
const cli = join(npm, "bin", "npm-cli.js");
// Use npm's bundled content cache. No workspace file chooses a cache path.
async function fetchLocked() {
    const fs = require("node:fs");
    const dir = join(process.env.HOME, ".npm-archives");
    if (fs.existsSync(dir)) {
        const { pipeline } = require("node:stream/promises");
        const cacache = require(join(npm, "node_modules", "cacache"));
        const cache = join(process.env.npm_config_cache || join(process.env.HOME, ".npm"), "_cacache");
        const files = fs.readdirSync(dir);
        async function seed() {
            while (files.length) {
                const file = files.pop();
                if (!/^[a-f0-9]{128}\.tgz$/.test(file)) throw Error("Invalid npm archive name");
                const integrity = "sha512-" + Buffer.from(file.slice(0, -4), "hex").toString("base64");
                await pipeline(fs.createReadStream(join(dir, file)), cacache.put.stream(cache, integrity, { integrity }));
            }
        }
        await Promise.all(Array.from({length: Math.min(8, files.length)}, seed));
    }
    const ran = spawnSync(process.execPath, [cli, ...process.argv.slice(1)], { stdio: "inherit" });
    if (ran.error) throw ran.error;
    if (ran.signal) process.kill(process.pid, ran.signal);
    if (ran.status !== 0) process.exit(ran.status);
    return missing();
}

// What npm installs here is the tree npm ci builds, with npm's own
// configuration, less what it leaves out: an optional package this
// platform or this Node cannot take, with each that only it needed (npm
// 11 marks those inert as it builds the tree, npm 10 as it installs, by
// the same checks), and what it is told to omit.
async function missing() {
    const arborist = join(npm, "node_modules", "@npmcli", "arborist");
    const Arborist = require(arborist);
    const optionalSet = require(join(arborist, "lib", "optional-set.js"));
    const { checkEngine, checkPlatform } = require(join(npm, "node_modules", "npm-install-checks"));
    const Npm = require(join(npm, "lib", "npm.js"));
    process.argv = [process.execPath, cli, ...process.argv.slice(1)];
    const configured = new Npm();
    await configured.load();
    // npm told to change nothing, or to write the lock alone, brought
    // nothing, as it was told.
    if (configured.config.get("dry-run") || configured.config.get("package-lock-only")) return [];
    const options = { ...configured.flatOptions, packageLock: true, path: configured.prefix, save: false };
    // As npm ci builds it: npm before 11.11.1 builds the tree over the
    // lock it loaded, on the same Arborist; later npm builds it anew.
    const arb = new Arborist(options);
    const semver = require(join(npm, "node_modules", "semver"));
    if (semver.lt(require(join(npm, "package.json")).version, "11.11.1")) await arb.loadVirtual();
    const ideal = await arb.buildIdealTree();
    const { npmVersion, nodeVersion, cpu, os, libc } = new Arborist(options).options;
    for (const node of ideal.inventory.values()) {
        if (!node.optional || node.inert) continue;
        try {
            checkEngine(node.package, npmVersion, nodeVersion, false);
            checkPlatform(node.package, false, { cpu, os, libc });
        } catch {
            for (const left of optionalSet(node)) left.inert = true;
        }
    }
    // As npm 10 reads it where a node has no way to say it itself.
    const omit = new Set(options.omit || []);
    const omitted = (node) =>
        typeof node.shouldOmit === "function"
            ? node.shouldOmit(omit)
            : (node.dev && omit.has("dev")) ||
              (node.optional && omit.has("optional")) ||
              (node.devOptional && omit.has("dev") && omit.has("optional")) ||
              (node.peer && omit.has("peer"));
    // The install reads each archive from the cache by the lock's digest,
    // wherever npm laid the package out.
    const cacache = require(join(npm, "node_modules", "cacache"));
    const wanted = [...ideal.inventory.values()].filter(
        (node) => !node.isProjectRoot && !node.isLink && !node.inert && !omitted(node),
    );
    const held = await Promise.all(
        wanted.map((node) => (node.integrity ? cacache.get.hasContent(options.cache, node.integrity) : true)),
    );
    return wanted.filter((_, index) => !held[index]).map((node) => node.location + "@" + node.version);
}

fetchLocked().then(
    (ids) => {
        if (ids.length > 0) {
            console.error("npm did not bring " + [...new Set(ids)].join(", ") + ", which it installs on this platform");
            process.exit(1);
        }
        process.exit(0);
    },
    (error) => {
        console.error("what npm brought could not be checked: " + (error && error.message));
        process.exit(1);
    },
);
