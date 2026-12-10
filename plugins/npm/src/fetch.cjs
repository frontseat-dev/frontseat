// Runs the npm that comes with this Node, the one the action's PATH runs
// (mise's npm runs it too), and fails where what npm left is short of
// what the lock says this platform and Node install. npm skips an
// optional dependency it could not bring and succeeds: a download that
// failed would leave a cache every offline install after it reads
// without the package.
const fs = require("node:fs");
const { dirname, join } = require("node:path");
const { spawnSync } = require("node:child_process");

const npm = join(dirname(dirname(process.execPath)), "lib", "node_modules", "npm");
const cli = join(npm, "bin", "npm-cli.js");
const run = (args, stdio) => spawnSync(process.execPath, [cli, ...args], { stdio });
const ran = run(process.argv.slice(1), "inherit");
if (ran.error) throw ran.error;
if (ran.signal) process.kill(process.pid, ran.signal);
if (ran.status !== 0) process.exit(ran.status);

// What npm was told to leave out, and the platform it installs for, as
// it reads them itself.
const told = run(["config", "get", "omit", "cpu", "os", "libc"], ["ignore", "pipe", "inherit"]);
if (told.error) throw told.error;
if (told.status !== 0) process.exit(told.status || 1);
const config = Object.fromEntries(
    told.stdout
        .toString()
        .split("\n")
        .filter((line) => line.includes("="))
        .map((line) => [line.slice(0, line.indexOf("=")), line.slice(line.indexOf("=") + 1)]),
);
const omit = new Set((config.omit || "").split(/[\s,]+/).filter(Boolean));
const environment = Object.fromEntries(
    ["cpu", "os", "libc"].filter((key) => config[key] && config[key] !== "null").map((key) => [key, config[key]]),
);

const { checkEngine, checkPlatform } = require(join(npm, "node_modules", "npm-install-checks"));
const { version } = require(join(npm, "package.json"));
const packages = JSON.parse(fs.readFileSync("package-lock.json", "utf8")).packages;
const optional = (entry) => entry.optional || entry.devOptional;
const omitted = (entry) =>
    (entry.dev && omit.has("dev")) ||
    (entry.optional && omit.has("optional")) ||
    (entry.devOptional && omit.has("dev") && omit.has("optional")) ||
    (entry.peer && omit.has("peer"));

// Where a dependency named `name` of the package at `from` is, as Node
// finds it: in the nearest node_modules above it that holds it.
function resolve(from, name) {
    for (let at = from; ; at = at.slice(0, Math.max(at.lastIndexOf("/node_modules/"), 0))) {
        const candidate = (at ? at + "/" : "") + "node_modules/" + name;
        if (packages[candidate]) return candidate;
        if (!at) return undefined;
    }
}
const into = new Map();
for (const [from, entry] of Object.entries(packages)) {
    for (const name of Object.keys({ ...entry.dependencies, ...entry.optionalDependencies, ...entry.peerDependencies })) {
        const to = resolve(from, name);
        if (to) into.set(to, [...(into.get(to) || []), from]);
    }
}

// An optional package npm leaves out for this platform or this Node, and
// each that only packages left out need.
const left = new Set(
    Object.keys(packages).filter((at) => {
        if (!at || !optional(packages[at])) return false;
        try {
            checkPlatform(packages[at], false, environment);
            checkEngine(packages[at], version, process.version, false);
            return false;
        } catch {
            return true;
        }
    }),
);
for (let grew = true; grew; ) {
    grew = false;
    for (const at of Object.keys(packages)) {
        const from = into.get(at) || [];
        if (at && !left.has(at) && optional(packages[at]) && from.length > 0 && from.every((one) => left.has(one))) {
            left.add(at);
            grew = true;
        }
    }
}

const missing = Object.entries(packages).filter(([at, entry]) => {
    if (!at || entry.link || omitted(entry) || left.has(at)) return false;
    try {
        return JSON.parse(fs.readFileSync(join(at, "package.json"), "utf8")).version !== entry.version;
    } catch {
        return true;
    }
});
if (missing.length > 0) {
    console.error(
        "npm did not bring " +
            missing.map(([at, entry]) => at + "@" + entry.version).join(", ") +
            ", which the lock says it installs on this platform",
    );
    process.exit(1);
}
