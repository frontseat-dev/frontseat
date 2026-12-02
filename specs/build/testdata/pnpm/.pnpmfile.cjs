// The workspace's own hooks, which pnpm loads as it installs, with what
// they require beside them.
const { same } = require('./pnpmfile-helper.cjs')
module.exports = { hooks: { readPackage(pkg) { return same(pkg) } } }
