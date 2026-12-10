// Runs the npm that comes with this Node, the one the action's PATH runs
// (mise's npm runs it too), as npm would, and fails where npm could not
// bring an optional dependency it would install here. npm skips such a
// dependency and succeeds: a download that failed would leave a cache
// every offline install after it reads without the package.
const fs = require("node:fs");
const { dirname, join, relative } = require("node:path");

const npm = join(dirname(dirname(process.execPath)), "lib", "node_modules", "npm");
const cli = join(npm, "bin", "npm-cli.js");
const logged = [];
process.on("log", (level, title, message, at) => {
    if (level === "verbose" && title === "reify" && message === "failed optional dependency") {
        logged.push(relative(process.cwd(), at));
    }
});
process.argv = [process.execPath, cli, ...process.argv.slice(1)];
require(cli);

// npm 10 says so too of a dependency it leaves out for this platform or
// this Node, and of each that only it needed: npm's own checks of the
// lock's entry tell those from one it could not bring.
function failed() {
    const { checkEngine, checkPlatform } = require(join(npm, "node_modules", "npm-install-checks"));
    const { version } = require(join(npm, "package.json"));
    const packages = JSON.parse(fs.readFileSync("package-lock.json", "utf8")).packages;
    const excluded = logged.filter((at) => {
        try {
            checkPlatform(packages[at], false);
            checkEngine(packages[at], version, process.version, false);
            return false;
        } catch {
            return true;
        }
    });
    const name = (at) => at.slice(at.lastIndexOf("node_modules/") + "node_modules/".length);
    const theirs = new Set(
        excluded.flatMap((at) => Object.keys({ ...packages[at]?.dependencies, ...packages[at]?.optionalDependencies })),
    );
    return logged.filter((at) => !excluded.includes(at) && !theirs.has(name(at)));
}

// After npm's own, which sets the code npm ends with.
process.on("exit", () => {
    if (logged.length > 0 && !process.exitCode) {
        const missing = failed();
        if (missing.length > 0) {
            console.error("npm could not bring " + missing.join(", ") + ", which it installs on this platform");
            process.exitCode = 1;
        }
    }
});
