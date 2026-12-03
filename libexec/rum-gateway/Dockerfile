FROM alpine:3.22
ARG TARGETARCH
COPY linux-${TARGETARCH}/rum-gateway /rum-gateway
USER 65534:65534
ENTRYPOINT ["/rum-gateway"]
