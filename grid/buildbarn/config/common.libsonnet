local store(address) = { grpc: { client: { address: address } } };
local storage = store('storage:8981');
local cache(entries) = {
  cacheSize: entries,
  cacheDuration: '60s',
  cacheReplacementPolicy: 'LEAST_RECENTLY_USED',
};
local base = [
  { name: 'ISA', value: 'aarch64' },
  { name: 'OSFamily', value: 'linux' },
];
local fixedRoot = { name: 'fixedRoot', value: '/slot/build/action/root' };
{
  // Both worker processes advertise one shared capacity for the host.
  workerId(name, slot, host):: {
    host: name,
    slot: slot,
    cpu: std.toString(std.max(1, host.cpus - 1)),
    memoryBytes: std.toString(std.floor(host.memory * 0.75)),
  },
  blockStore(file, size, index, newBlocks):: {
    keyLocationMap: index + {
      maximumGetAttempts: 16,
      maximumPutAttempts: 64,
    },
    oldBlocks: 8,
    currentBlocks: 24,
    newBlocks: newBlocks,
    blocksOnBlockDevice: {
      source: { file: { path: file, sizeBytes: size } },
      spareBlocks: 3,
    },
  },
  persistentStore(name, size, index, newBlocks=1)::
    local root = '/var/lib/frontseat/' + name;
    self.blockStore(root + '/blocks', size, {
      onBlockDevice: { file: { path: root + '/key_location_map', sizeBytes: index } },
    }, newBlocks) + {
      persistent: { stateDirectoryPath: root + '/persistent_state', minimumEpochInterval: '300s' },
    },
  recording: { properties: base + [fixedRoot] },
  recordingPlatforms: [
    { properties: base +
      (if writable then [{ name: 'changes', value: 'v1' }] else []) +
      [fixedRoot, { name: 'observe', value: 'v2' }] }
    for writable in [false, true]
  ],
  queues: [
    {
      mode: mode,
      name: 'arm64-' + mode,
      platform: {
        properties: base + (if mode == 'egress' then [{ name: 'network', value: mode }] else []),
      },
    }
    for mode in ['offline', 'egress']
  ],
  readCaches(chunks):: {
    cdcParameterCache: cache(16),
    chunkMappingCache: cache(32768),
    chunkCache: cache(chunks),
  },
  blobstore: self.blobstoreFor(storage),
  blobstoreFor(storage):: {
    contentAddressableStorage: { chunkStorage: storage, chunkMappingStorage: storage },
    actionCache: { completenessChecking: { backend: storage, maximumTotalTreeSizeBytes: 64 * 1024 * 1024 } },
  },
  fileSystemAccessCache: storage,
  maximumMessageSizeBytes: 16 * 1024 * 1024,
  global: {},
}
