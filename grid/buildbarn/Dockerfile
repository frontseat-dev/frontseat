FROM ghcr.io/jdx/mise:2026.12.4@sha256:4a17663483f4ca51d52fb5cee31ad9bff217ea484f4f20739aea8e08b51c29cd AS mise
FROM --platform=$BUILDPLATFORM ghcr.io/jdx/mise:2026.12.4@sha256:4a17663483f4ca51d52fb5cee31ad9bff217ea484f4f20739aea8e08b51c29cd AS bootstrap
FROM --platform=$BUILDPLATFORM buildpack-deps:bookworm-scm@sha256:f72a59dae9cb6862c944362ab93ec2d99cda8d2b8dbbabfb4b0b8a2ae832ebae AS build
COPY --from=bootstrap /usr/local/bin/mise /usr/local/bin/mise
WORKDIR /src
COPY mise.toml mise.lock ./
ENV MISE_TRUSTED_CONFIG_PATHS=/src MISE_LOCKED=1 GOTOOLCHAIN=local
RUN mise install go && ln -s "$(mise where go)/bin/go" /usr/local/bin/go
COPY build/grid/go.* build/grid/
COPY common/confine/go.* common/confine/
WORKDIR /src/build/grid
RUN go mod edit -replace github.com/frontseat-dev/frontseat/common/confine=../../common/confine && go mod download
COPY common/confine/ /src/common/confine/
COPY build/grid/internal/action/ internal/action/
COPY build/grid/worker/ worker/
COPY build/grid/cmd/runner/ cmd/runner/
ARG TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOARCH=$TARGETARCH go build -mod=readonly -o /runner ./cmd/runner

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
COPY --from=build /runner /usr/local/bin/runner
COPY --from=mise /usr/local/bin/mise /usr/local/bin/mise
ENTRYPOINT ["/usr/local/bin/runner"]
