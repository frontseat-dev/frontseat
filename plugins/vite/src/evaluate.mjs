const { resolveConfig } = await import("vite");
const { resolve } = await import("node:path");
const { existsSync } = await import("node:fs");
let custom = false;
const seen = {
  name: "frontseat-builder",
  enforce: "post",
  config(user) {
    custom = typeof user.builder?.buildApp === "function";
  },
};
const config = await resolveConfig({ plugins: [seen] }, "build", "production", "production");
const builds = (name) => {
  const build = config.environments[name].build;
  const input = build.rolldownOptions?.input ?? build.rollupOptions?.input;
  return (
    Boolean(build.lib) ||
    typeof build.ssr === "string" ||
    input != null ||
    (name === "client" && existsSync(resolve(config.root, "index.html")))
  );
};
const names = config.builder
  ? Object.keys(config.environments)
  : [config.build.ssr ? "ssr" : "client"];
const chosen =
  Boolean(config.builder) && (custom || config.getSortedPlugins("buildApp").length > 0);
const outputs = { outDirs: [], optionalOutDirs: [] };
for (const name of names.filter(builds)) {
  const { outDir, write } = config.environments[name].build;
  const dirs = chosen || write === false ? outputs.optionalOutDirs : outputs.outDirs;
  dirs.push(repositoryPath(resolve(config.root, outDir)));
}
await (await import("node:fs/promises")).writeFile(process.argv[1], JSON.stringify(outputs));
