# Use the same OS, build tools and mise as the local ARM64 workers.
FROM frontseat-buildbarn-runner-arm64:local
ENTRYPOINT []
ARG DEV_UID
ARG DEV_GID
RUN (getent group "$DEV_GID" >/dev/null || groupadd --gid "$DEV_GID" dev) \
    && useradd --uid "$DEV_UID" --gid "$DEV_GID" --create-home --shell /bin/bash dev \
    && install -d -o dev -g "$DEV_GID" /work /work/dist /work/target
USER dev
ENV HOME=/home/dev \
    PATH=/work/dist/bin:/home/dev/.local/share/mise/shims:${PATH} \
    MISE_TRUSTED_CONFIG_PATHS=/work \
    MISE_LOCKED=1
WORKDIR /work
RUN mkdir -p ~/.local/share/mise ~/.cache ~/go ~/.cargo/registry \
    && mkdir -m 700 -p ~/.config/frontseat/storage
COPY --chown=${DEV_UID}:${DEV_GID} --chmod=600 build.yaml /home/dev/.config/frontseat/build.yaml
CMD ["sleep", "infinity"]
