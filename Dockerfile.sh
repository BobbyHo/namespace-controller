#!/usr/bin/env bash
set -euo pipefail

cat << 'EOF'
# Build the manager binary.
FROM cgr.dev/chainguard/go AS builder

WORKDIR /workspace

# Copy the Go Modules manifests and download dependencies first so that the
# module cache layer is reused on source-only changes.
COPY go.mod go.mod
COPY go.sum go.sum
RUN go mod download

# Copy sources.
COPY main.go main.go
COPY internal/ internal/
COPY pkg/ pkg/
COPY scheme/ scheme/

# Build a statically linked binary with debug info stripped.
RUN CGO_ENABLED=0 GOOS=linux go build -a -trimpath -ldflags="-s -w" -o manager main.go

# Use a minimal distroless image — no shell, no package manager, nothing extra.
FROM cgr.dev/chainguard/static:latest
WORKDIR /
COPY --from=builder /workspace/manager .
USER 65532:65532

ENTRYPOINT ["/manager"]

# Build-time metadata baked in as OCI labels.
ARG BUILD_DATE
ARG SOURCE_COMMIT
LABEL org.opencontainers.image.created="${BUILD_DATE}"
LABEL org.opencontainers.image.revision="${SOURCE_COMMIT}"
LABEL org.opencontainers.image.source="https://github.com/BobbyHo/namespace-controller"
LABEL org.opencontainers.image.title="namespace-controller"
EOF
