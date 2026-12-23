// The names are arguments, never code. A matching file is advisory only.
const fs = require('node:fs');
const copies = [];
for (const file of process.argv.slice(1)) {
  const source = fs.readFileSync(file, 'utf8').replace(/^\s*\/\/.*$/gm, '');
  if (/\b(?:cp|cpSync|copyFile|copyFileSync)\s*\(/.test(source) &&
      /['"`]src(?:\/assets|['"`]\s*,\s*['"`]assets)(?:\/|['"`])/.test(source)) {
    copies.push(file);
  }
}

if (copies.length) {
  console.error('warning: ' + copies.join(', ') +
    ' copies assets outside ng build. Files may be missing. Use angular.json assets, ' +
    'copy-webpack-plugin in an existing custom webpack build, or a custom action with ' +
    'inputs, outputs and generates into src/assets in catalog-info.yaml.');
}
