FROM golang:1.27-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/proxypress-server ./cmd/proxypress-server

FROM alpine:3.24

RUN apk add --no-cache ca-certificates \
    && adduser -D -H -u 10001 proxypress

WORKDIR /app
COPY --from=builder /out/proxypress-server /app/proxypress-server
COPY proxy-press.html og.png ./
COPY assets/ ./assets/
# Runtime dependencies must remain available when Compose mounts custom assets.
COPY assets/vendor/jspdf.umd.min.js ./runtime-assets/vendor/jspdf.umd.min.js
COPY assets/studio3/ ./runtime-assets/studio3/
COPY assets/vendor/fonts/ ./runtime-assets/vendor/fonts/

RUN mkdir -p cache && chown -R proxypress cache
USER proxypress

ENV HOST=0.0.0.0 \
    PORT=8642 \
    NO_BROWSER=1

EXPOSE 8642

HEALTHCHECK --interval=30s --timeout=5s --retries=3 CMD wget -qO- http://127.0.0.1:8642/healthz >/dev/null || exit 1

CMD ["/app/proxypress-server"]
