local common = import 'common.libsonnet';

// The asset service: what a daemon asks for a download, a URL and the
// sha256 of what it serves, through the Remote Asset API. It fetches the
// URL once, over HTTP, checks the sha256 before it keeps anything, puts
// the content in the grid's store and remembers the answer in a cache of
// its own by URL and checksum: every repository and daemon of the grid
// shares one download. There is no proxy: it fetches a URL from where
// the URL says. It shares the container's loopback with the stack's
// other services, so a URL that names the loopback reaches them; what
// answers there without a credential (the gateway's health) can be read
// back through it. Holding its fetches to public addresses is the work of
// the stack's downloads (design: no proxy), and is not done yet. It keeps
// what it fetched under the address and the checksum together, so what a
// request without a checksum stored answers no request with one. Nothing
// pushes an asset: the Push API accepts no instance
// (allowUpdatesForInstances). The push authorizer is the service's own
// leave to record what it fetched, and is not what holds the Push API
// shut.
{
  grpcServers: [{
    listenAddresses: [':8983'],
    authenticationPolicy: { allow: {} },
  }],
  contentAddressableStorage: common.blobstore.contentAddressableStorage,
  // What it fetched is remembered in an action cache of its own, which
  // this process alone holds, on the stack's volume: never the grid's,
  // which only a worker writes, since what the asset service writes
  // there any client of it has it write. Over completeness checking of
  // the grid's store, so that an answer that names content the store
  // has let go is a miss, and fetched again.
  assetCache: {
    actionCache: {
      completenessChecking: {
        backend: {
          // As the bb-storage bb_remote_asset is built with says a local
          // store (027bd797, which moved the key-location map's options
          // into keyLocationMap), and not as the grid's own storage, of
          // an older bb-storage, says it.
          'local': {
            keyLocationMap: {
              onBlockDevice: {
                file: { path: '/var/lib/frontseat/assets-cache/key_location_map', sizeBytes: 16 * 1024 * 1024 },
              },
              maximumGetAttempts: 16,
              maximumPutAttempts: 64,
            },
            oldBlocks: 8,
            currentBlocks: 24,
            newBlocks: 1,
            blocksOnBlockDevice: {
              source: {
                file: { path: '/var/lib/frontseat/assets-cache/blocks', sizeBytes: 64 * 1024 * 1024 },
              },
              spareBlocks: 3,
            },
            persistent: {
              stateDirectoryPath: '/var/lib/frontseat/assets-cache/persistent_state',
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
