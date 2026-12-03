FROM scratch
ARG TARGETARCH
COPY linux-${TARGETARCH}/alert-sink /alert-sink
USER 65534:65534
ENTRYPOINT ["/alert-sink"]
