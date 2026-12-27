import { writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { resolve } from 'node:path';

const requireFromPackage = createRequire(resolve('package.json'));
const { workspace, requireFromCli } = await angularWorkspace(requireFromPackage);
const { WorkspaceNodeModulesArchitectHost } = requireFromCli('@angular-devkit/architect/node');
const architect = new WorkspaceNodeModulesArchitectHost(workspace, process.cwd());
const profile = process.argv[2];
const projects = Object.create(null);
let builderMajor;
for (const [name, project] of workspace.projects) {
  const targets = Object.create(null);
  for (const target of ['build', 'test']) {
    const definition = project.targets.get(target);
    if (!definition) continue;
    const selected = target === 'build' && Object.hasOwn(definition.configurations ?? {}, profile);
    const { outputPath, runner } = await architect.getOptionsForTarget({
      project: name,
      target,
      configuration: selected ? profile : undefined,
    });
    targets[target] = { builder: definition.builder, selected, options: { outputPath, runner } };
  }
  projects[name] = { targets };
  if (targets.test?.builder === '@angular/build:unit-test') {
    try {
      const { version } = requireFromPackage('@angular/build/package.json');
      builderMajor = Number(version.split('.')[0]);
    } catch (error) {
      // Missing test tooling only affects the test target.
      if (error.code !== 'MODULE_NOT_FOUND') throw error;
    }
  }
}
writeFileSync(process.argv[1], JSON.stringify({ projects, builderMajor }));
