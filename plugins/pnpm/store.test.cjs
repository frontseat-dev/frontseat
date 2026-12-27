// Exercise pnpm's native store with a counting origin and no caching proxy.
// The producer and each consumer have separate homes and verification caches.
const assert = require("node:assert/strict");
const { execFile, execFileSync } = require("node:child_process");
const { createHash } = require("node:crypto");
const { once } = require("node:events");
const fs = require("node:fs");
const { createServer } = require("node:http");
const { tmpdir } = require("node:os");
const { join } = require("node:path");
const test = require("node:test");
const { promisify } = require("node:util");

const run = promisify(execFile);
const launch = fs.readFileSync(join(__dirname, "src/registry.cjs"), "utf8");
const version = "1.0.0";

test("pnpm reuses the common archive across different frozen locks", async t => {
    const root = fs.mkdtempSync(join(tmpdir(), "pnpm-shared-"));
    t.after(() => fs.rmSync(root, { recursive: true, force: true }));
    const packages = new Map();
    fs.mkdirSync(join(root, "package"));
    for (const name of ["common", "left", "right"]) {
        const manifest = { name, version };
        fs.writeFileSync(join(root, "package/package.json"), JSON.stringify(manifest));
        const bytes = execFileSync("tar", ["-czf", "-", "package"], { cwd: root });
        const integrity = "sha512-" + createHash("sha512").update(bytes).digest("base64");
        packages.set(name, { manifest, bytes, integrity });
    }
    const requests = [];
    const origin = createServer((req, res) => {
        requests.push(req.url);
        const name = req.url.split("/")[1];
        const pkg = packages.get(name);
        if (!pkg) return res.writeHead(404).end();
        const path = "/" + name + "/-/" + name + "-" + version + ".tgz";
        if (req.url === path) return res.end(pkg.bytes);
        if (req.url !== "/" + name) return res.writeHead(404).end();
        const dist = { tarball: registry + path, integrity: pkg.integrity };
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify({
            name, versions: { [version]: { ...pkg.manifest, dist } },
            "dist-tags": { latest: version }, time: { [version]: "2020-01-01T00:00:00Z" },
        }));
    });
    origin.listen(0, "127.0.0.1");
    await once(origin, "listening");
    t.after(() => origin.close());
    const registry = "http://127.0.0.1:" + origin.address().port;

    function project(name, names, workspace = true) {
        const cwd = join(root, name);
        fs.mkdirSync(cwd);
        if (workspace) {
            fs.writeFileSync(join(cwd, "package.json"), '{"private":true}');
            fs.writeFileSync(join(cwd, "pnpm-workspace.yaml"), "packages:\n  - app\n");
            fs.mkdirSync(join(cwd, "app"));
        }
        const dependencies = Object.fromEntries(names.map(n => [n, version]));
        fs.writeFileSync(join(cwd, workspace ? "app/package.json" : "package.json"), JSON.stringify({ name, dependencies }));
        const lock = [
            "lockfileVersion: '9.0'", "settings:", "  autoInstallPeers: true",
            "  excludeLinksFromLockfile: false", "importers:", workspace ? "  .: {}\n  app:" : "  .:", "    dependencies:",
            ...names.map(n => "      " + n + ": {specifier: " + version + ", version: " + version + "}"),
            "packages:",
            ...names.map(n => "  " + n + "@" + version + ":\n    resolution: {integrity: " + packages.get(n).integrity + "}"),
            "snapshots:", ...names.map(n => "  " + n + "@" + version + ": {}"), "",
        ].join("\n");
        fs.writeFileSync(join(cwd, "pnpm-lock.yaml"), lock);
        return cwd;
    }
    function pnpm(cwd, ...args) {
        const env = { PATH: process.env.PATH, HOME: cwd, CI: "true", COREPACK_ENABLE_NETWORK: "0" };
        if (!args.includes("--offline")) env.PNPM_CONFIG_REGISTRY = registry;
        return run(process.execPath, [
            "--input-type=commonjs", "-e", launch, ...args, "--ignore-scripts",
            "--store-dir", ".pnpm-store", "--cache-dir", ".pnpm-cache",
        ], { cwd, env, timeout: 30000 });
    }
    const archives = () => requests.filter(path => path.endsWith(".tgz")).sort();
    const common = "/common/-/common-1.0.0.tgz";
    const unique = ["/left/-/left-1.0.0.tgz", "/right/-/right-1.0.0.tgz"];
    const sides = ["left", "right"];
    // Control for any implicit cache outside the two fresh stores.
    await Promise.all(sides.map(n => pnpm(project("cold-" + n, ["common", n]),
        "install", "--frozen-lockfile", "--ignore-pnpmfile")));
    assert.deepEqual(archives(), [common, common, ...unique]);
    requests.length = 0;

    // Stage one verified response in independent clean homes.
    const archiveRoot = join(root, "archives");
    const hash = createHash("sha512").update(packages.get("common").bytes).digest("hex");
    const response = await fetch(registry + common);
    const payload = Buffer.from(await response.arrayBuffer());
    assert.equal(createHash("sha512").update(payload).digest("hex"),hash);
    fs.mkdirSync(join(archiveRoot, ".npm-archives"),{ recursive:true });
    fs.writeFileSync(join(archiveRoot, ".npm-archives", hash + ".tgz"),payload);
    function stage(cwd) {
        fs.cpSync(join(archiveRoot, ".npm-archives"), join(cwd, ".npm-archives"), { recursive: true });
    }
    for (const side of sides) {
        const cwd = project("archive-" + side, ["common", side]);
        stage(cwd);
        fs.writeFileSync(join(cwd, ".pnpmfile.cjs"), 'throw Error("project hook ran during fetch")');
        await pnpm(cwd, "install", "--frozen-lockfile", "--ignore-pnpmfile");
    }
    assert.deepEqual(archives(), [common, ...unique]);
    const npmHome = join(root, "npm");
    stage(npmHome);
    fs.writeFileSync(join(npmHome, "package.json"), JSON.stringify({ name: "test", dependencies: { common: version } }));
    fs.writeFileSync(join(npmHome, "package-lock.json"), JSON.stringify({lockfileVersion: 3, packages: {
        "": { name: "test", dependencies: { common: version } },
        "node_modules/common": { version, resolved: registry + common, integrity: packages.get("common").integrity },
    }}));
    const npm = fs.readFileSync(join(__dirname, "../npm/src/fetch.cjs"), "utf8");
    const npmFetch = () => run(process.execPath, ["--input-type=commonjs", "-e", npm, "ci", "--ignore-scripts", "--no-audit", "--no-fund"],
        { cwd: npmHome, env: { HOME: npmHome, PATH: process.env.PATH, npm_config_registry: registry, npm_config_update_notifier: "false" }, timeout: 15000 });
    await npmFetch();
    assert.deepEqual(archives(), [common, ...unique]);
    const corrupt = cwd => fs.writeFileSync(join(cwd, ".npm-archives", hash + ".tgz"), packages.get("left").bytes);
    corrupt(npmHome);
    await assert.rejects(npmFetch(), error => /integrity|checksum/i.test(error.stderr));
    const tampered = project("tampered", ["common"]);
    stage(tampered);
    corrupt(tampered);
    await assert.rejects(pnpm(tampered, "install", "--frozen-lockfile", "--ignore-pnpmfile"),
        error => /integrity|checksum/i.test(error.stdout + error.stderr));
    assert.deepEqual(archives(), [common, ...unique]);
    requests.length = 0;

    const seed = project("seed", ["common"], false);
    await pnpm(seed, "fetch", "--ignore-pnpmfile");
    assert.deepEqual(archives(), [common]);
    const workspaces = sides.map(n => project("uses-" + n, ["common", n]));
    await Promise.all(workspaces.map(async cwd => {
        fs.cpSync(join(seed, ".pnpm-store"), join(cwd, ".pnpm-store"), { recursive: true });
        await pnpm(cwd, "install", "--frozen-lockfile", "--ignore-pnpmfile");
    }));
    assert.deepEqual(archives(), [common, ...unique]);
    // One native store can also supply both frozen installs offline.
    // Keep each consumer's manifests and lock. Only the store and the
    // registry verification cache come from the combined fetch.
    requests.length = 0;
    const combined = project("combined", ["common", ...sides], false);
    await pnpm(combined, "fetch", "--ignore-pnpmfile");
    assert.deepEqual(archives(), [common, ...unique]);
    async function verifyOffline(prefix, stores) {
        const before = requests.length;
        const offline = sides.map((n, i) => {
            const cwd = join(root, prefix + n);
            fs.mkdirSync(join(cwd, "app"), { recursive: true });
            for (const path of ["package.json", "app/package.json", "pnpm-lock.yaml",
                "pnpm-workspace.yaml", ".pnpm-store", ".pnpm-cache"]) {
                const from = path.startsWith(".pnpm-") ? stores[i] : workspaces[i];
                fs.cpSync(join(from, path), join(cwd, path), { recursive: true });
            }
            return cwd;
        });
        for (const [i, cwd] of offline.entries()) {
            await pnpm(cwd, "install", "--offline", "--frozen-lockfile");
            for (const name of ["common", sides[i]]) {
                const file = join(cwd, "app/node_modules", name, "package.json");
                assert.deepEqual(JSON.parse(fs.readFileSync(file)), packages.get(name).manifest);
            }
        }
        assert.equal(requests.length, before);
        return offline;
    }
    await verifyOffline("offline-", workspaces);
    const offline = await verifyOffline("combined-", sides.map(() => combined));
    const before = requests.length;
    // Keep the same workspace and metadata. Change only the expected hash.
    const bad = offline[0];
    for (const path of ["node_modules", "app/node_modules"]) {
        fs.renameSync(join(bad, path), join(bad, path + ".installed"));
    }
    const lock = join(bad, "pnpm-lock.yaml");
    fs.writeFileSync(lock, fs.readFileSync(lock, "utf8").replace(
        packages.get("common").integrity, packages.get("right").integrity,
    ));
    await assert.rejects(pnpm(bad, "install", "--offline", "--frozen-lockfile"),
        err => (err.stdout + err.stderr).includes("ERR_PNPM_NO_OFFLINE_TARBALL"));
    assert.equal(requests.length, before);
});
