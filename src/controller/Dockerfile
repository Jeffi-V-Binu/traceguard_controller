# Stage 1: Static Go binary builder
FROM golang:1.26-alpine AS builder

WORKDIR /src

# Download dependencies first for better layer caching
COPY go.mod go.sum ./
RUN go mod download

# Copy controller source and build a static binary
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /out/traceguard-controller ./cmd/controller

# Stage 2: Minimal non-root distroless runtime
FROM gcr.io/distroless/static:nonroot

COPY --from=builder /out/traceguard-controller /usr/local/bin/traceguard-controller

# Standard TraceGuard ports:
#   8080 - HTTP API (Trap, Admin, Reports, /healthz, /readyz, /metrics)
#   4317 - OTLP/gRPC Receiver
#   4318 - OTLP/HTTP Receiver
#   9091 - Optional gRPC Trap Server
EXPOSE 8080 4317 4318 9091

USER nonroot:nonroot

ENTRYPOINT ["/usr/local/bin/traceguard-controller"]
