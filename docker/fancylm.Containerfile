ARG RUNTIME_BASE=debian:bookworm-slim

FROM --platform=$BUILDPLATFORM node:24-bookworm-slim AS ui
WORKDIR /src/ui
COPY ui/package*.json ui/.npmrc ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY ui/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS source
WORKDIR /src
COPY . .
RUN make src
COPY --from=ui /src/internal/server/ui_dist ./internal/server/ui_dist
ARG TARGETOS
ARG TARGETARCH
ARG FANCYLM_REVISION=devel
ARG FANCYLM_VERSION=devel
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -tags embed_ui,embed_src \
      -ldflags="-s -w -X main.version=${FANCYLM_VERSION} -X main.commit=${FANCYLM_REVISION} -X main.date=$(date -u +%FT%TZ)" \
      -o /out/fancylm .

FROM source AS kubeswap
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w -X main.version=${FANCYLM_REVISION} -X main.buildTime=$(date -u +%FT%TZ)" \
      -o /out/kubeswap ./cmd/kubeswap

FROM kubeswap AS wrappers
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -o /out/vllm-wrapper ./cmd/vllm-wrapper

FROM scratch AS unified-binaries
COPY --from=wrappers /out/ /bin/
COPY LICENSE.md README.md /share/doc/fancylm/

FROM docker:29-cli AS docker-client

FROM ${RUNTIME_BASE} AS router
ARG FANCYLM_REVISION=devel
ARG FANCYLM_VERSION=devel
ARG FANCYLM_BUILD_DATE
LABEL org.opencontainers.image.title="FancyLM" \
      org.opencontainers.image.description="OpenAI-compatible local model server and router" \
      org.opencontainers.image.version=$FANCYLM_VERSION \
      org.opencontainers.image.created=$FANCYLM_BUILD_DATE \
      org.opencontainers.image.url="https://github.com/TheFancyRobot/FancyLM" \
      org.opencontainers.image.source="https://github.com/TheFancyRobot/FancyLM" \
      org.opencontainers.image.revision=$FANCYLM_REVISION
ENV HOME=/app
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 app \
    && useradd --uid 10001 --gid 10001 --home-dir /app --create-home app
COPY --from=docker-client /usr/local/bin/docker /usr/local/bin/docker
COPY --from=source /out/fancylm /usr/local/bin/fancylm
COPY --from=kubeswap /out/kubeswap /usr/local/bin/kubeswap
COPY LICENSE.md README.md /usr/local/share/doc/fancylm/
COPY --chmod=755 docker/unified/run.sh /usr/local/bin/run.sh
COPY docker/config.example.yaml /etc/fancylm/config/config.yaml
WORKDIR /app
USER 10001:10001
EXPOSE 8080
RUN fancylm -config /etc/fancylm/config/config.yaml -validate
HEALTHCHECK CMD curl -fsS http://localhost:8080/health || exit 1
ENTRYPOINT ["/usr/local/bin/run.sh"]
CMD []

# The Vulkan image supplies the launcher, its shared libraries and drivers.
# Keep them together so the engine runs against the distribution it was built for.
FROM router AS with-sd
RUN ln -s /sd-server /app/sd-server && /app/sd-server --help >/dev/null

FROM router AS engine-free
