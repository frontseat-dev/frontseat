FROM ghcr.io/jdx/mise:2026.12.4@sha256:4a17663483f4ca51d52fb5cee31ad9bff217ea484f4f20739aea8e08b51c29cd AS mise
FROM buildpack-deps:trixie-scm@sha256:89616a31658cb4824ce7265ae639c9240d91662ac28a88538e644b5ae277e02f AS runtime
# A pinned push must clear previously configured destinations. Resolve
# local paths only, without opening a transport.
RUN set -eu; repo=$(mktemp -d); cd "$repo"; git init -q; \
    git remote add origin /first; git config remote.origin.pushurl /other; \
    urls=$(git -c remote.origin.url= -c remote.origin.url=/chosen -c remote.origin.pushurl= remote get-url --push --all origin); \
    test "$urls" = /chosen; cd /; rm -rf "$repo"
# Rust needs a C linker, Node needs libatomic and .NET needs ICU.
# Drop the base image's Mercurial and its Python. node-gyp uses mise's Python.
RUN sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
    && apt-get update \
    && apt-get purge -y --auto-remove mercurial python3 python3-minimal \
    && ! command -v python3 \
    && apt-get install -y --no-install-recommends gcc g++ make libc6-dev libatomic1 libicu76 \
    && rm -rf /var/lib/apt/lists/*
# Copy the cleaned filesystem so no base layer ships a Python interpreter.
FROM scratch
COPY --from=runtime / /
COPY --from=mise /usr/local/bin/mise /usr/local/bin/mise
