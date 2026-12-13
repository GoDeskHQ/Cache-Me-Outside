# Production image: one cmod binary serving the API and the built web app.
#   docker build -f deploy/cmod/Dockerfile -t cache-me-outside/cmod .
FROM node:24-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build && npm run check:shell

FROM golang:1.27.3-bookworm AS build
ENV GOTOOLCHAIN=local CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/cmod ./cmd/cmod
COPY internal/cmod ./internal/cmod
COPY internal/compat ./internal/compat
COPY internal/migrate ./internal/migrate
COPY internal/resp ./internal/resp
ARG VERSION=dev
RUN go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/cmod ./cmd/cmod && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/cmod /usr/local/bin/cmod
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=web /src/web/dist /srv/web
ENV CMO_LISTEN=0.0.0.0:8080 CMO_DATABASE_URL=sqlite:///data/cmod.db CMO_WEB_DIR=/srv/web
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/cmod"]
CMD ["serve"]
