FROM alpine:3.22
ARG TARGETARCH
COPY linux-${TARGETARCH}/profile-gateway /profile-gateway
ENTRYPOINT ["/profile-gateway"]
