# Build on the native architecture and cross-compile, which avoids slow emulation
FROM --platform=$BUILDPLATFORM docker.io/library/golang:1.27.5-alpine AS builder
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY *.go ./
COPY templates ./templates

ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o dyn-proxy-go .

FROM gcr.io/distroless/static-debian13:nonroot
LABEL org.opencontainers.image.source="https://github.com/hmdmph/Dyn-Proxy-Go" \
      org.opencontainers.image.licenses="MIT"

COPY --from=builder /app/dyn-proxy-go /dyn-proxy-go
USER nonroot:nonroot
EXPOSE 8080

# The image has no shell, so the binary checks itself
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD ["/dyn-proxy-go", "-healthcheck"]

ENTRYPOINT ["/dyn-proxy-go"]
