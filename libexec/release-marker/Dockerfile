FROM alpine:3.22
ARG TARGETARCH
COPY linux-${TARGETARCH}/release-marker /release-marker
USER 65534:65534
ENTRYPOINT ["/release-marker"]
