# syntax=docker/dockerfile:1

# Base images are pinned by digest. The tag in front of it is only there for
# readers. To refresh
# one, see docs/handbook/getting-started.md (base images).

# magnitude as WebAssembly, which the game service embeds (ADR 0008). The tag
# matches magnitude/rust-toolchain.toml; rustup reads that file and adds the
# wasm32-unknown-unknown target it lists. Every image build runs this stage,
# but only game uses the result; BuildKit's cache makes it cheap for the others.
FROM rust:1.98.1-slim-trixie@sha256:4cd829461bd5c4d511c32e269da9cb8929223b666519d8004e35fc8d1d771ab7 AS wasm
WORKDIR /src/magnitude
COPY magnitude/ ./
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/magnitude/target \
    rustup show active-toolchain && \
    rustup target add wasm32-unknown-unknown && \
    cargo build --locked --profile wasm --target wasm32-unknown-unknown -p magnitude-wasm && \
    cp target/wasm32-unknown-unknown/wasm/magnitude_wasm.wasm /magnitude.wasm

FROM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
# CMD names the service to build (gateway, calculate, history, game, config or deadletter); compose
# passes it, and the build fails without it.
ARG CMD
# .git is not in the build context, so debug.ReadBuildInfo cannot find the
# version. It is passed in instead and linked as main.buildVersion. Without it
# the image reports "devel".
ARG VERSION=devel
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# .dockerignore leaves out any local copy; the image embeds the one built above.
COPY --from=wasm /magnitude.wasm internal/game/magwasm/magnitude.wasm
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    test -n "${CMD}" && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.buildVersion=${VERSION}" -o /out/app ./cmd/${CMD}

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
ARG VERSION=devel
LABEL org.opencontainers.image.title="over-engineered-calculator" \
      org.opencontainers.image.version="${VERSION}"
COPY --from=build /out/app /app
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app"]
# No shell or curl in this image: every service binary probes its own /healthz
# (liveness only; /readyz is not used) through internal/platform/healthprobe.
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/app", "healthcheck"]
