local storage = { grpc: { client: { address: 'storage:8981' } } };
{
  queues: [
    {
      mode: mode,
      name: 'arm64-' + mode,
      platform: {
        properties: [
          { name: 'ISA', value: 'aarch64' },
          { name: 'OSFamily', value: 'linux' },
        ] + (if mode == 'egress' then [{ name: 'network', value: mode }] else []),
      },
    }
    for mode in ['offline', 'egress']
  ],
  blobstore: {
    contentAddressableStorage: { chunkStorage: storage, chunkMappingStorage: storage },
    actionCache: { completenessChecking: { backend: storage, maximumTotalTreeSizeBytes: 64 * 1024 * 1024 } },
  },
  fileSystemAccessCache: storage,
  maximumMessageSizeBytes: 16 * 1024 * 1024,
  global: {},
}
