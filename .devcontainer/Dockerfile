# Use the same OS, build tools and mise as the local ARM64 workers.
FROM frontseat-toolchain-arm64:local
ARG DEV_UID
ARG DEV_GID
RUN (getent group "$DEV_GID" >/dev/null || groupadd --gid "$DEV_GID" dev) \
    && useradd --uid "$DEV_UID" --gid "$DEV_GID" --create-home --shell /bin/bash dev \
    && install -d -o dev -g "$DEV_GID" /work /work/dist /work/target
USER dev
# Use the Linux cache volume for temporary repositories. The image
# overlay cannot establish change-time reliability across daemon restarts.
ENV HOME=/home/dev \
    PATH=/work/dist/bin:/home/dev/.local/share/mise/shims:${PATH} \
    TMPDIR=/home/dev/.cache \
    MISE_TRUSTED_CONFIG_PATHS=/work \
    MISE_LOCKED=1
WORKDIR /work
RUN mkdir -p ~/.local/share/mise ~/.cache ~/go ~/.cargo/registry \
    && mkdir -m 700 -p ~/.config/frontseat/storage
# The base image's Git lacks sparse-checkout check-rules.
COPY --chown=${DEV_UID}:${DEV_GID} config.toml mise.lock /home/dev/.config/mise/
COPY --chown=${DEV_UID}:${DEV_GID} --chmod=600 build.yaml /home/dev/.config/frontseat/build.yaml
CMD ["sleep", "infinity"]
