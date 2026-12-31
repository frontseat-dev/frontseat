const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const { join } = require("node:path");
const { tmpdir } = require("node:os");
const { spawnSync } = require("node:child_process");

const launch = fs.readFileSync(join(__dirname, "src/registry.cjs"), "utf8");

function fixture(t) {
    const cwd = fs.mkdtempSync(join(tmpdir(), "pnpm-registry-"));
    t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
    fs.writeFileSync(join(cwd, "pnpm"), '#!/bin/sh\nprintf "%s\\n" "$@"\n', { mode: 0o755 });
    return (env, ...args) => spawnSync(process.execPath, [
        "--input-type=commonjs", "-e", launch, "install", ...args, "--cache-dir", ".pnpm-cache",
    ], { cwd, encoding: "utf8", env: { PATH: cwd, ...env } });
}

for (const [env, expected] of [
    [{}, "https://registry.npmjs.org/"],
    [{ npm_config_registry: "http://mirror/npm/" }, "http://mirror/npm/"],
    [{ PNPM_CONFIG_REGISTRY: "https://mirror/npm/", npm_config_registry: "https://other/" }, "https://mirror/npm/"],
]) {
    test("offline install keeps the fetch registry " + expected, t => {
        const run = fixture(t);
        for (const result of [run(env, "--ignore-scripts"), run({}, "--offline")]) {
            assert.equal(result.status, 0, result.stderr);
            assert.ok(result.stdout.split("\n").includes("--config.registry=" + expected));
        }
    });
}

test("a pinned pnpm never checks the registry for a newer CLI during workspace verification", t => {
    const run = fixture(t);
    const result = run({}, "--frozen-lockfile", "--ignore-pnpmfile", "--ignore-scripts");
    assert.equal(result.status, 0, result.stderr);
    const args = result.stdout.split("\n");
    assert.ok(args.includes("--frozen-lockfile"));
    assert.ok(args.includes("--config.update-notifier=false"));
    const offline = run({}, "--offline", "--frozen-lockfile");
    assert.equal(offline.status, 0, offline.stderr);
    assert.ok(!offline.stdout.includes("update-notifier"));
});

test("invalid registries fail before pnpm runs without printing secrets", t => {
    const run = fixture(t);
    for (const value of ["https://secret@mirror/", "https://mirror/?secret", "https://mirror/#secret", "file:///secret", "secret"]) {
        const result = run({ PNPM_CONFIG_REGISTRY: value });
        assert.equal(result.status, 1);
        assert.equal(result.stdout, "");
        assert.match(result.stderr, /pnpm requires/);
        assert.doesNotMatch(result.stderr, /secret/);
    }
    assert.equal(run({}, "--offline").status, 1);
});

test("macOS reads the fetched SQLite store without creating WAL files during offline install", t => {
    const run = fixture(t);
    const option = "--config.frozen-store=true";
    const online = run({}, "--ignore-scripts");
    assert.equal(online.status, 0, online.stderr);
    assert.ok(!online.stdout.includes(option));
    const offline = run({}, "--offline", "--frozen-lockfile");
    assert.equal(offline.status, 0, offline.stderr);
    assert.equal(offline.stdout.split("\n").includes(option), process.platform === "darwin");
});

test("a macOS standalone pnpm uses its own module even when its binary aliases pnpx", t => {
    const cwd = fs.mkdtempSync(join(tmpdir(), "pnpm-alias-"));
    t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
    fs.mkdirSync(join(cwd, "dist"));
    fs.writeFileSync(join(cwd, "pnpm"), "#!/bin/sh\nexit 9\n", { mode: 0o755 });
    fs.linkSync(join(cwd, "pnpm"), join(cwd, "pnpx"));
    fs.writeFileSync(join(cwd, "dist/pnpm.mjs"), "console.log(process.argv[2])");
    const result = spawnSync(process.execPath, ["--input-type=commonjs", "-e",
        'Object.defineProperty(process, "platform", {value:"darwin"});' + launch,
        "install", "--cache-dir", ".pnpm-cache"], { cwd, encoding: "utf8", env: { PATH: cwd } });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout.trim(), "install");
});
