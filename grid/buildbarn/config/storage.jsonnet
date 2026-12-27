local common = import 'common.libsonnet';
local mib = 1024 * 1024;
local disk(name, size, index, newBlocks=1) = {
  local root = '/var/lib/frontseat/' + name,
  keyLocationMap: {
    onBlockDevice: { file: { path: root + '/key_location_map', sizeBytes: index } },
    maximumGetAttempts: 16,
    maximumPutAttempts: 64,
  },
  oldBlocks: 8,
  currentBlocks: 24,
  newBlocks: newBlocks,
  blocksOnBlockDevice: {
    source: { file: { path: root + '/blocks', sizeBytes: size } },
    spareBlocks: 3,
  },
  persistent: { stateDirectoryPath: root + '/persistent_state', minimumEpochInterval: '300s' },
};
local access = { getAuthorizer: { allow: {} }, putAuthorizer: { allow: {} } };

{
  grpcServers: [{
    listenAddresses: [':8981'],
    authenticationPolicy: { allow: {} },
  }],
  maximumMessageSizeBytes: common.maximumMessageSizeBytes,
  global: common.global,
  contentAddressableStorageServer: access + {
    maximumChunkCount: 65536,
    contentAddressableStorage: {
      chunkStorage: {
        'local': disk('chunks', 30 * 1024 * mib, 1920 * mib, 3) + {
          chunkingParameters: { minChunkSizeBytes: 262144, horizonSizeBytes: 65536 },
        },
      },
      chunkMappingStorage: { 'local': disk('mappings', 2 * 1024 * mib, 128 * mib) },
    },
    findMissingAuthorizer: { allow: {} },
  },
  actionCache: access + { backend: { 'local': disk('actions', 256 * mib, 64 * mib) } },
  fileSystemAccessCache: access + { backend: { 'local': disk('fsac', 20 * mib, mib) } },
}
