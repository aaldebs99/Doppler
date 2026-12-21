# syntax=docker/dockerfile:1
#
# One image, one static binary:
#
#     build (golang, on the builder's own platform) ──> runtime (distroless/static, no shell)
#
#   docker build --build-arg VERSION=v1.2.3 -t doppler .     (`mise run build:image` builds :dev)
#
# The build stage always runs natively on the BUILD platform and cross-compiles for the TARGET
# platform with GOOS/GOARCH. A CGO_ENABLED=0 Go binary needs no target libc, so a multi-arch build
# (build-image.yml's linux/amd64 + linux/arm64) never runs the Go toolchain under QEMU.

# Keep in lockstep with .mise/config.toml and both go.mod files (`mise run ratchet:pins`).
# renovate: datasource=docker depName=golang
ARG GO_VERSION=1.27.5

# --- build: the Go toolchain, cross-compiling for $TARGETOS/$TARGETARCH.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-trixie AS build
# The go command's default telemetry mode ("local") starts a background child process that can
# outlive a RUN step. A layer still in use when the next step mounts it fails that step ("device
# or resource busy" from overlayfs on recent kernels), and a build has no use for telemetry anyway.
# The mode is a config file, not an environment variable, so it takes a command.
RUN go telemetry off
WORKDIR /src
# Module files first, so the download layer is reused across source-only changes. `go.sum*` and
# `internal*` are wildcards on purpose: BuildKit copies nothing for a wildcard that matches
# nothing, where a missing literal path fails the build, and a module without dependencies has no
# go.sum.
COPY go.mod go.sum* ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY cmd/ ./cmd/
COPY internal* ./internal/
# Set by BuildKit from --platform; declared here so they are in scope for this stage.
ARG TARGETOS TARGETARCH
# Stamped into `doppler version`; a release passes its tag (vX.Y.Z), :main `main-<commit>`.
ARG VERSION=dev
# Same flags as `mise run release:binaries`: static (CGO_ENABLED=0), no builder paths (-trimpath),
# no symbol table or DWARF (-s -w).
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/doppler ./cmd/doppler

# --- runtime: distroless/static = CA certificates, tzdata and /etc/passwd, nothing else. No
# shell, no package manager.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/doppler /doppler
# Numeric so Kubernetes' runAsNonRoot check can verify it without reading /etc/passwd.
USER 65532:65532
# /healthz and /status.
EXPOSE 8080
ENTRYPOINT ["/doppler"]
CMD ["serve"]
