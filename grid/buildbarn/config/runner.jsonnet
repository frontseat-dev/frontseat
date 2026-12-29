{
  buildDirectoryPath: '/worker/build',
  grpcServers: [{
    listenPaths: ['/worker/runner'],
    authenticationPolicy: { allow: {} },
  }],
  cleanProcessTable: true,
  setTmpdirEnvironmentVariable: true,
  global: {},
}
