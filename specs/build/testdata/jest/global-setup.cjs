const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
const {execFileSync} = require('node:child_process');
module.exports = async () => {
  // Jest is run itself, from the package's own installation, in the
  // package's directory: no script ran it, nor a package manager.
  assert.equal(process.env.npm_lifecycle_event, undefined);
  assert.equal(process.env.npm_command, undefined);
  assert.equal(fs.realpathSync(process.argv[1]), fs.realpathSync(path.join(path.dirname(require.resolve('jest/package.json')), 'bin', 'jest.js')));
  assert.equal(fs.realpathSync(process.cwd()), fs.realpathSync(__dirname));
  // Its own entry finds node on PATH (`#!/usr/bin/env node`). A real
  // lookup catches an environment that merely claims to hold it.
  assert.equal(execFileSync('node', ['--version'], {encoding: 'utf8'}).trim(), process.version);
  const marker = path.join(process.env.TMPDIR, 'jest-suite-started');
  fs.writeFileSync(marker, 'one suite\n', {flag: 'wx'});
  process.env.JEST_SUITE_MARKER = marker;
};
