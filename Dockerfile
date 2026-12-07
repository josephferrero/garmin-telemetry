FROM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /garmin-telemetry ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates && \
    addgroup -S appuser && adduser -S -G appuser appuser && \
    mkdir -p /data && chown appuser:appuser /data

COPY --from=builder /garmin-telemetry /usr/local/bin/garmin-telemetry

USER appuser
WORKDIR /data
ENV PORT=8080 \
    DATA_DIR=/data \
    TRUST_PROXY=true

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["/usr/local/bin/garmin-telemetry"]
