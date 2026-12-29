FROM scratch
COPY bb_scheduler /bb_scheduler
ENTRYPOINT ["/bb_scheduler"]
