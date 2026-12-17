# MZInbox: static Go binary on distroless (non-root). SMTP inside on 2525
# (publish host 25 → 2525), HTTP on 8080 (put a TLS proxy in front).
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=0.23.0
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/mzinbox ./cmd/mzinbox && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.title="MZInbox" \
      org.opencontainers.image.description="Self-hosted disposable inbox: receive-only SMTP or Cloudflare Email Routing, web UI, admin and API" \
      org.opencontainers.image.url="https://github.com/mz-space/mzinbox" \
      org.opencontainers.image.source="https://github.com/mz-space/mzinbox" \
      org.opencontainers.image.vendor="MZ Space" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/mzinbox /mzinbox
COPY --from=build --chown=65532:65532 /out/data /data
ENV MZINBOX_DB=/data/mzinbox.db MZINBOX_SMTP_ADDR=:2525 MZINBOX_HTTP_ADDR=:8080
EXPOSE 2525 8080
VOLUME /data
USER 65532:65532
ENTRYPOINT ["/mzinbox"]
