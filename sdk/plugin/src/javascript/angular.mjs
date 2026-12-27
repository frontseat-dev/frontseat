// Use the CLI's DevKit, including when pnpm isolates its dependencies.
async function angularWorkspace(requireFromPackage) {
  const requireFromCli = createRequire(requireFromPackage.resolve('@angular/cli/package.json'));
  const { workspaces } = requireFromCli('@angular-devkit/core');
  const { NodeJsSyncHost } = requireFromCli('@angular-devkit/core/node');
  const { workspace } = await workspaces.readWorkspace(
    resolve('angular.json'),
    workspaces.createWorkspaceHost(new NodeJsSyncHost()),
  );
  return { workspace, requireFromCli };
}
