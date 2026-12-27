local common = import 'common.libsonnet';
{
  blobstore: common.blobstore,
  maximumMessageSizeBytes: common.maximumMessageSizeBytes,
  scheduler: { address: 'scheduler:8986' },
  global: common.global,
  buildDirectories: [{
    local root = '/queues/' + queue.name,
    local offline = queue.mode == 'offline',
    native: {
      buildDirectoryPath: root + '/build',
      cacheDirectoryPath: root + '/cache',
      maximumCacheFileCount: if offline then 100000 else 10000,
      maximumCacheSizeBytes: (if offline then 4 else 1) * 1024 * 1024 * 1024,
      cacheReplacementPolicy: 'LEAST_RECENTLY_USED',
    },
    runners: [{
      endpoint: { address: 'unix://' + root + '/runner' },
      concurrency: 2,
      platform: queue.platform,
      workerId: { host: 'compose', slot: queue.name },
    }],
  } for queue in common.queues],
  inputDownloadConcurrency: 10,
  outputUploadConcurrency: 10,
  directoryCache: {
    maximumCount: 1000,
    maximumSizeBytes: 1024 * 1024,
    cacheReplacementPolicy: 'LEAST_RECENTLY_USED',
  },
}
