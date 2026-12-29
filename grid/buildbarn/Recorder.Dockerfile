FROM scratch
COPY bb_worker /bb_worker
ENTRYPOINT ["/bb_worker"]
