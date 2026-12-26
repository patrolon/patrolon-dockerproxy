# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
#   docker build -t ghcr.io/patrolon/patrolon-dockerproxy:0.0.1 .
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG TARGETOS TARGETARCH VERSION=0.0.1
WORKDIR /work
COPY go.mod LICENSE ./
COPY src/ src/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOWORK=off \
    go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/dockerproxy ./src/cmd/dockerproxy \
    && mkdir /out/run /out/licenses \
    && cp LICENSE /out/licenses/patrolon-dockerproxy \
    && cp /usr/local/go/LICENSE /out/licenses/go

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
LABEL org.opencontainers.image.source="https://github.com/patrolon/patrolon-dockerproxy" \
      org.opencontainers.image.licenses="AGPL-3.0-or-later" \
      org.opencontainers.image.authors="Orkun KARAKUŞ"
COPY --from=build /out/licenses /licenses
COPY --from=build /out/dockerproxy /dockerproxy
# A named volume mounted here inherits this ownership.
COPY --from=build --chown=65532:65532 /out/run /run/patrolon
USER 65532:65532
HEALTHCHECK --interval=10s --timeout=5s --start-interval=1s --start-period=10s CMD ["/dockerproxy", "-healthcheck"]
ENTRYPOINT ["/dockerproxy"]
