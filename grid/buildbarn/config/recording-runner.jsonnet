(import 'base.jsonnet') + {
  buildDirectoryPath: '/slot/build',
  // One action at a time in a dedicated container. Never mount a host
  // or shared directory at /tmp in a recording runner.
  cleanTemporaryDirectories: ['/tmp'],
}
