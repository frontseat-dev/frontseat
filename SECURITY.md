# Security Policy

## Supported Versions

Frontseat is in preview. Only the `main` branch is supported, and fixes
land there.

## Reporting a Vulnerability

Please do not report security issues in public issues, pull requests or
discussions. Report them privately through this repository's
[GitHub security advisories](https://github.com/frontseat-dev/frontseat/security/advisories/new).

Include:

* a description of the issue and its impact,
* the steps to reproduce it, ideally with a small repository or command,
* the revision you tested, your host architecture and container runtime,
* and, if known, mitigations.

Remove tokens, credentials and private source from anything you share.
If the issue is confirmed, it is fixed on `main` and disclosed through a
GitHub security advisory.

## Scope

The Build CLI runs a user-owned daemon and uses the configured REAPI
endpoint. Treat build settings, plugins and remote execution services as
trusted. Keep tokens private and use TLS for remote connections.

The [local Buildbarn example](grid/buildbarn/README.md) is intended for
trusted projects on a single-user machine. Its unauthenticated services
listen on loopback. Jobs can share state through worker files and caches.
Do not expose it to other hosts or use it for untrusted submissions.
