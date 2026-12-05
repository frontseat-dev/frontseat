import { spawnSync } from 'node:child_process';
import { existsSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, resolve } from 'node:path';

const [result, ...projects] = process.argv.slice(1);
const requireFromPackage = createRequire(resolve('package.json'));
const manifest = JSON.parse(readFileSync('package.json', 'utf8'));
const dependsOn = (name) =>
  Object.hasOwn(manifest.dependencies ?? {}, name) ||
  Object.hasOwn(manifest.devDependencies ?? {}, name);
const claimed = new Set();

// Read Angular's workspace model, including the unit-test builder's default.
if (dependsOn('@angular/cli') && existsSync('angular.json')) {
  const requireFromCli = createRequire(requireFromPackage.resolve('@angular/cli/package.json'));
  const { workspaces } = requireFromCli('@angular-devkit/core');
  const { NodeJsSyncHost } = requireFromCli('@angular-devkit/core/node');
  const { workspace } = await workspaces.readWorkspace(
    resolve('angular.json'),
    workspaces.createWorkspaceHost(new NodeJsSyncHost()),
  );
  for (const project of workspace.projects.values()) {
    for (const target of project.targets.values()) {
      for (const options of [target.options, ...Object.values(target.configurations ?? {})]) {
        if (typeof options?.tsConfig === 'string') {
          claimed.add(resolve(options.tsConfig));
        }
      }
      if (target.builder === '@angular/build:unit-test' && !target.options?.tsConfig) {
        const spec = resolve(project.root, 'tsconfig.spec.json');
        if (existsSync(spec)) claimed.add(spec);
      }
    }
  }
}

if (dependsOn('vite') && (
  existsSync('index.html') ||
  ['js', 'mjs', 'ts', 'cjs', 'mts', 'cts'].some((extension) => existsSync('vite.config.' + extension))
)) {
  const { resolveConfig } = await import('vite');
  const config = await resolveConfig({}, 'build', 'production', 'production');
  for (const environment of Object.values(config.environments ?? {})) {
    const options = environment.build.rolldownOptions;
    if (typeof config.tsconfig === 'string') {
      claimed.add(config.tsconfig);
    } else if (typeof options?.tsconfig === 'string') {
      claimed.add(resolve(options.cwd ?? process.cwd(), options.tsconfig));
    }
  }
}

if (dependsOn('tsdown')) {
  const { version } = requireFromPackage('tsdown/package.json');
  // tsdown 0.21.9 added both observation hooks. Older releases could
  // reach the real build without calling them.
  const [major, minor, patch] = version.split('.').map((part) => parseInt(part, 10));
  if (major === 0 && (minor < 21 || (minor === 21 && patch < 9))) {
    throw new Error('tsdown 0.21.9 or newer is required to resolve whether it names a tsconfig');
  }
  const { build } = await import('tsdown');
  const stop = new Error('frontseat: resolved tsdown configuration');
  const plugin = {
    name: 'frontseat-tsconfig',
    tsdownConfig(config) {
      // Keep the distinction before tsdown searches for tsconfig.json.
      const explicit = typeof config.tsconfig === 'string';
      return {
        plugins: [{
          name: 'frontseat-resolved-tsconfig',
          tsdownConfigResolved(resolved) {
            if (explicit && typeof resolved.tsconfig === 'string') {
              claimed.add(resolved.tsconfig);
            }
            resolved.hooks = { 'build:prepare': () => { throw stop; } };
          },
        }],
      };
    },
  };
  try {
    await build({ logLevel: 'silent', plugins: [plugin], hooks: { 'build:prepare': () => { throw stop; } } });
  } catch (error) {
    if (error !== stop && !String(error?.message).includes('No input files')) throw error;
  }
}

const typescriptManifest = requireFromPackage.resolve('typescript/package.json');
const { bin } = JSON.parse(readFileSync(typescriptManifest, 'utf8'));
const tsc = resolve(dirname(typescriptManifest), typeof bin === 'string' ? bin : bin.tsc);

function configPath(project) {
  return statSync(project, { throwIfNoEntry: false })?.isDirectory()
    ? resolve(project, 'tsconfig.json')
    : project;
}

const configs = Object.create(null);
const queue = projects.map((project) => configPath(resolve(project)));
for (const file of queue) {
  if (Object.hasOwn(configs, file)) continue;
  const shown = spawnSync(process.execPath, [tsc, '--showConfig', '--project', file], {
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
  });
  if (shown.error) throw shown.error;
  if (shown.status !== 0) {
    const diagnostic = shown.stdout + shown.stderr;
    if (/^error TS1800[23]:/.test(diagnostic) && !/\nerror TS(?!1800[23]:)/.test(diagnostic)) {
      configs[file] = { compilerOptions: {}, files: [], references: [] };
      continue;
    }
    process.stderr.write(diagnostic);
    process.exit(shown.status ?? 1);
  }

  const config = JSON.parse(shown.stdout);
  const options = config.compilerOptions ?? {};
  const directory = dirname(file);
  for (const key of ['outDir', 'declarationDir', 'outFile', 'rootDir', 'tsBuildInfoFile']) {
    if (typeof options[key] === 'string') options[key] = resolve(directory, options[key]);
  }
  const references = (config.references ?? []).map(({ path }) => configPath(resolve(directory, path)));
  configs[file] = {
    compilerOptions: options,
    files: (config.files ?? []).map((path) => resolve(directory, path)),
    references,
  };
  queue.push(...references);
}

writeFileSync(result, JSON.stringify({ configs, claimed: [...claimed] }));
