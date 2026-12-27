local common = import 'common.libsonnet';

// The asset service can fetch URLs reachable from its container.
// Only trusted clients should have access. The service can record its
// fetches, but no instance accepts a client push.
{
  grpcServers: [{
    listenAddresses: [':8983'],
    authenticationPolicy: { allow: {} },
  }],
  contentAddressableStorage: common.blobstore.contentAddressableStorage,
  // What it fetched is remembered in an action cache of its own, which
  // this process alone holds, on the Compose volume: never the grid's,
  // which only a worker writes, since what the asset service writes
  // there any client of it has it write. Over completeness checking of
  // the grid's store, so that an answer that names content the store
  // has let go is a miss, and fetched again.
  assetCache: {
    actionCache: {
      completenessChecking: {
        backend: {
          'local': {
            keyLocationMap: {
              onBlockDevice: {
                file: { path: '/var/lib/frontseat/assets/key_location_map', sizeBytes: 16 * 1024 * 1024 },
              },
              maximumGetAttempts: 16,
              maximumPutAttempts: 64,
            },
            oldBlocks: 8,
            currentBlocks: 24,
            newBlocks: 1,
            blocksOnBlockDevice: {
              source: {
                file: { path: '/var/lib/frontseat/assets/blocks', sizeBytes: 64 * 1024 * 1024 },
              },
              spareBlocks: 3,
            },
            persistent: {
              stateDirectoryPath: '/var/lib/frontseat/assets/persistent_state',
              minimumEpochInterval: '300s',
            },
          },
        },
        maximumTotalTreeSizeBytes: 64 * 1024 * 1024,
      },
    },
  },
  fetcher: { http: {} },
  fetchAuthorizer: { allow: {} },
  pushAuthorizer: { allow: {} },
  allowUpdatesForInstances: [],
  maximumMessageSizeBytes: common.maximumMessageSizeBytes,
  global: common.global,
}
