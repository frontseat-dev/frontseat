# third-party-proto

Protos the contracts use and do not own, copied in at a pinned
version so a build never reaches the Buf Schema Registry: of a grid's
actions only a fetch has a network, and only to the proxy. Never
edited here; excluded from our lint and breaking rules.

Every contract imports `google/api/field_behavior.proto`. The plugin
contract imports `google/rpc/status.proto`. No contract imports
`google/rpc/code.proto` or `google/rpc/error_details.proto`: the plugin
SDK's generator (`sdk/plugin/generate`) writes their Rust beside the
plugin contract's, so that a plugin has the canonical codes and the
details of a failure.

| File | From | Version | License |
|---|---|---|---|
| `google/api/field_behavior.proto` | `buf.build/googleapis/googleapis` | commit `8ac61b9e502343289c8c42b17aa5b245` | Apache-2.0 (header) |
| `google/rpc/error_details.proto` | `buf.build/googleapis/googleapis` | commit `8ac61b9e502343289c8c42b17aa5b245` | Apache-2.0 (header) |
| `google/rpc/status.proto`, `google/rpc/code.proto` | `buf.build/googleapis/googleapis` | commit `8ac61b9e502343289c8c42b17aa5b245` | Apache-2.0 (header) |
| `google/api/annotations.proto`, `google/api/http.proto`, `google/api/client.proto`, `google/api/launch_stage.proto`, `google/longrunning/operations.proto` | `buf.build/googleapis/googleapis` | commit `8ac61b9e502343289c8c42b17aa5b245` | Apache-2.0 (header) |
| `build/bazel/remote/execution/v2/remote_execution.proto`, `build/bazel/semver/semver.proto` | `github.com/bazelbuild/remote-apis` | `v0.0.0-20260331222004-becdd8f9ff81`, the version `build/engine/go.mod` requires | Apache-2.0 (header) |
| `buildbarn/inputrootaccess/inputrootaccess.proto` | `github.com/buildbarn/bb-remote-execution`, `pkg/proto/inputrootaccess/`, branch `frontseat/observe` | commit `08d1b03` | Apache-2.0 (the repository's) |

Buildbarn's record of what an observed action touched
(`buildbarn/inputrootaccess`) is read by the daemon alone, which reads
what an observing worker kept of an action; the Remote Execution API's
protos and what they import are here for it to import. Its Go is
generated into the daemon's grid client (`buf.gen.observe.yaml`); the
others' Go is not generated here, and it names the Remote Execution API's
as `github.com/bazelbuild/remote-apis` publishes it.

To update one: `buf export <module>:<version> -o <dir>` (or copy it from
the Go module or repository the table names), copy the file over, and
change the version here. Their Go code is not generated here: it is
`google.golang.org/genproto/googleapis/{api/annotations,rpc/errdetails}`,
the packages each file's `go_package` names.
