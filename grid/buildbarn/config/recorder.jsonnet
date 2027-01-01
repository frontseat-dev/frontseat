local common = import 'common.libsonnet';
local quota = 4 * 1024 * 1024 * 1024;
local slots = ['observe', 'observe-2', 'observe-3', 'observe-4', 'changes'];
(import 'worker.jsonnet') + {
  // Only immutable recording slots use whole-file FUSE passthrough.
  fuseInputCache: {
    directory: '/backing',
    maximumSizeBytes: 4 * 1024 * 1024 * 1024,
    maximumFileCount: 150000,
  },
  // The slots read the same toolchain concurrently through FUSE.
  blobstore+: {
    contentAddressableStorage+: common.readCaches(1024) + {
      // Cache immutable input chunks across slots. Writes and presence
      // checks still go to storage. The in-memory index starts empty.
      chunkStorage: {
        readCaching: {
          slow: common.blobstore.contentAddressableStorage.chunkStorage,
          fast: {
            'local': common.blockStore('/read-cache', 4 * 1024 * 1024 * 1024, {
              inMemory: { entries: 262144 },
            }, newBlocks=3),
          },
          replicator: { deduplicating: { 'local': {} } },
        },
      },
    },
  },
  filePool: { blockDevice: { file: { path: '/scratch', sizeBytes: std.length(slots) * quota } } },
  buildDirectories: [{
    fixedActionDirectory: { name: 'action' },
    virtual: {
      maximumExecutionTimeoutCompensation: '3600s',
      maximumWritableFileUploadDelay: '60s',
      mount: {
        mountPath: '/slots/' + slot + '/build',
        fuse: {
          mountMethod: 'DIRECT',
          allowOther: true,
          disableReaddirplus: true,
          directoryEntryValidity: '300s',
          inodeAttributeValidity: '300s',
        },
      },
      inputRootAccessRecording: { platformPropertyName: 'observe' },
    } + (if slot == 'changes' then {
      inputRootChanges: { platformPropertyName: 'changes' },
    } else {}),
    runners: [{
      endpoint: { address: 'unix:///sockets/' + slot + '/runner' },
      concurrency: 1,
      buildDirectoryOwnerUserId: 65532,
      buildDirectoryOwnerGroupId: 65532,
      maximumFilePoolFileCount: 1000000,
      maximumFilePoolSizeBytes: quota,
      recordInputRootAccesses: true,
      platform: common.recording,
      workerId: common.workerId('compose', slot, import '/host.json'),
    }],
  } for slot in slots],
}
