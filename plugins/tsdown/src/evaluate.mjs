const { build } = await import("tsdown");
const stop = new Error("frontseat: resolved");
const outDirs = [];
const rewrites = [];
const optionalOutDirs = [];
const { resolve } = await import("node:path");
const plugin = {
  name: "frontseat-resolved",
  async tsdownConfigResolved(config) {
    outDirs.push(config.outDir);
    const copies = typeof config.copy === "function" ? await config.copy(config) : config.copy;
    for (const entry of [copies ?? []].flat())
      if (entry && typeof entry === "object" && entry.to)
        optionalOutDirs.push(resolve(config.cwd, entry.to));
    if (config.exe) outDirs.push(resolve(config.cwd, config.exe.outDir || "build"));
    if (config.exports) rewrites.push(config.pkg.packageJsonPath);
    config.hooks = {
      "build:prepare": () => {
        throw stop;
      },
    };
  },
};
try {
  await build({ entry: { frontseat: "package.json" }, logLevel: "silent", plugins: [plugin] });
} catch (error) {
  if (error !== stop) throw error;
}
const entries = {
  name: "frontseat-entries",
  tsdownConfigResolved(config) {
    config.hooks = {
      "build:prepare": () => {
        throw stop;
      },
    };
  },
};
try {
  await build({ logLevel: "silent", plugins: [entries] });
} catch (error) {
  if (error !== stop && String(error?.message).includes("No input files")) {
    outDirs.length = 0;
    optionalOutDirs.length = 0;
    rewrites.length = 0;
  }
}
await (
  await import("node:fs/promises")
).writeFile(
  process.argv[1],
  JSON.stringify({
    outDirs: outDirs.map(repositoryPath),
    optionalOutDirs: optionalOutDirs.map(repositoryPath),
    rewrites: rewrites.map(repositoryPath),
  }),
);
