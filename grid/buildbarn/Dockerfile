FROM ghcr.io/jdx/mise:2026.12.4@sha256:4a17663483f4ca51d52fb5cee31ad9bff217ea484f4f20739aea8e08b51c29cd AS mise
FROM buildpack-deps:bookworm-scm@sha256:f72a59dae9cb6862c944362ab93ec2d99cda8d2b8dbbabfb4b0b8a2ae832ebae AS runtime
# Rust needs a C linker, Node needs libatomic and .NET needs ICU.
# Drop the base image's Mercurial and its Python. node-gyp uses mise's Python.
RUN sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
    && apt-get update \
    && apt-get purge -y --auto-remove mercurial python3 python3-minimal \
    && ! command -v python3 \
    && apt-get install -y --no-install-recommends gcc g++ make libc6-dev libatomic1 libicu72 \
    && rm -rf /var/lib/apt/lists/*
# Copy the cleaned filesystem so no base layer ships a Python interpreter.
FROM scratch
COPY --from=runtime / /
COPY --from=mise /usr/local/bin/mise /usr/local/bin/mise
