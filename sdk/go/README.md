# Frontseat Go SDK

Use `github.com/frontseat-dev/frontseat/sdk/go/buildclient` to call a
build daemon. Configure the daemon address and token with
`buildclient.New(address, buildclient.WithToken(token))`. Keep the token
private. See [daemon settings](../../docs/build-settings.md).

The `entity` package parses catalog references. The generated build and
shared type bindings live under `sdk/go/api/frontseat`. Regenerate them from
the repository root with `mise run protos`.
