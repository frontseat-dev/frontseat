// The workspace's own hooks, which pnpm loads as it installs.
module.exports = { hooks: { readPackage(pkg) { return pkg } } }
