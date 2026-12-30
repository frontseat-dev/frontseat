// Native worker attached to the local Compose grid through OrbStack.
local common = import 'common.libsonnet';
local host = import 'host.json';
local root = host.root;
local storage = { grpc: { client: { address: 'storage.frontseat-buildbarn.orb.local:8981' } } };
local base = [
  { name: 'ISA', value: 'aarch64' },
  { name: 'OSFamily', value: 'darwin' },
];
local quota = 4 * 1024 * 1024 * 1024;
local runner(slot, properties=[]) = {
  endpoint: { address: 'unix://' + root + '/' + slot + '.sock' },
  concurrency: 1,
  platform: { properties: base + properties },
  workerId: common.workerId('macos', slot, host),
  buildDirectoryOwnerUserId: host.uid,
  buildDirectoryOwnerGroupId: host.gid,
};
(import 'worker.jsonnet') + {
  scheduler: { address: 'scheduler.frontseat-buildbarn.orb.local:8986' },
  blobstore: common.blobstoreFor(storage) + {
    contentAddressableStorage+: common.readCaches(256),
  },
  filePool: { blockDevice: { file: { path: root + '/scratch', sizeBytes: quota } } },
  buildDirectories: [
    {
      fixedActionDirectory: { name: 'action' },
      virtual: {
        maximumExecutionTimeoutCompensation: '3600s',
        maximumWritableFileUploadDelay: '60s',
        mount: {
          mountPath: root + '/build',
          nfsv4: {
            darwin: { socketPath: root + '/nfs.sock' },
            enforcedLeaseTime: '120s',
            announcedLeaseTime: '60s',
          },
        },
        inputRootAccessRecording: { platformPropertyName: 'observe' },
      },
      runners: [runner('observe') + {
        recordInputRootAccesses: true,
        maximumFilePoolFileCount: 1000000,
        maximumFilePoolSizeBytes: quota,
      }],
    },
    {
      native: {
        buildDirectoryPath: root + '/native',
        cacheDirectoryPath: root + '/cache',
        maximumCacheFileCount: 100000,
        maximumCacheSizeBytes: quota,
        cacheReplacementPolicy: 'LEAST_RECENTLY_USED',
      },
      runners: [
        runner('plain'),
        runner('services', [{ name: 'frontseat-runner', value: 'native-v1' }]),
        runner('setup', [{ name: 'frontseat-runner', value: 'native-v2' }]) + {
          endpoint: { address: 'unix://' + root + '/services.sock' },
        },
        runner('egress', [{ name: 'network', value: 'egress' }]),
      ],
    },
  ],
}
