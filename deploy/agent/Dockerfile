# cmo-agent image: the node agent that reconciles instances and reports metrics.
#   docker build -f deploy/agent/Dockerfile -t cache-me-outside/cmo-agent .
FROM golang:1.27.3-bookworm AS build
ENV GOPROXY="https://proxy.golang.org|direct"
ENV GOTOOLCHAIN=local CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
# Module downloads retry with backoff and fall back to direct VCS fetches when
# the module proxy times out (a TLS handshake timeout failed a CI run once).
RUN for i in 1 2 3 4 5; do go mod download && break; [ "$i" = 5 ] && exit 1; echo "go mod download failed (attempt $i); retrying in $((i * 10))s" >&2; sleep $((i * 10)); done
COPY cmd/cmo-agent ./cmd/cmo-agent
COPY internal/agent ./internal/agent
COPY internal/platform ./internal/platform
COPY internal/resp ./internal/resp
ARG VERSION=dev
RUN go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/cmo-agent ./cmd/cmo-agent && mkdir -p /out/state

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/cmo-agent /usr/local/bin/cmo-agent
COPY --from=build --chown=65532:65532 /out/state /state
ENV CMO_AGENT_STATE=/state
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s --retries=3 CMD ["/usr/local/bin/cmo-agent", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/cmo-agent"]
