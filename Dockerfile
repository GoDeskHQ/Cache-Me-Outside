# Cache-Me-Outside
# Builds this source tree (not the upstream Valkey image) into a small runtime
# image. The process drops to the non-root `valkey` user before the server starts.
# redis-* names are compatibility symlinks installed by the Valkey Makefile.

FROM debian:bookworm-slim AS build

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        build-essential \
        ca-certificates \
        pkg-config \
        libssl-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
COPY . .

# distclean drops any host object files that slipped into the build context.
RUN make distclean || true \
    && make -j"$(nproc)" BUILD_TLS=yes \
    && make install BUILD_TLS=yes PREFIX=/opt/cmo \
    && make -C modules/timeseries \
    && make -C modules/array \
    && make -C modules/probabilistic \
    && make -C modules/vectorset \
    && mkdir -p /opt/cmo/lib \
    && cp modules/timeseries/timeseries.so /opt/cmo/lib/timeseries.so \
    && cp modules/array/array.so /opt/cmo/lib/array.so \
    && cp modules/probabilistic/probabilistic.so /opt/cmo/lib/probabilistic.so \
    && cp modules/vectorset/vectorset.so /opt/cmo/lib/vectorset.so

FROM debian:bookworm-slim AS runtime

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        ca-certificates \
        gosu \
        libssl3 \
        openssl \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system --gid 999 valkey \
    && useradd --system --uid 999 --gid valkey --home-dir /data --shell /usr/sbin/nologin valkey \
    && mkdir -p /data /etc/cache-me-outside \
    && chown valkey:valkey /data \
    && chmod 750 /data

COPY --from=build /opt/cmo/bin/ /usr/local/bin/
COPY --from=build /opt/cmo/lib/ /usr/local/lib/cmo/
COPY deploy/valkey.conf /etc/cache-me-outside/valkey.conf
COPY deploy/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
COPY deploy/healthcheck.sh /usr/local/bin/healthcheck.sh

RUN chmod 755 /usr/local/bin/docker-entrypoint.sh /usr/local/bin/healthcheck.sh \
    && chmod 644 /etc/cache-me-outside/valkey.conf

LABEL org.opencontainers.image.title="Cache-Me-Outside" \
      org.opencontainers.image.description="Cache Me Outside: Redis-protocol-compatible caching platform" \
      org.opencontainers.image.licenses="BSD-3-Clause" \
      org.opencontainers.image.source="https://github.com/GoDeskHQ/Cache-Me-Outside"

EXPOSE 6379
VOLUME ["/data"]
WORKDIR /data

HEALTHCHECK --interval=5s --timeout=3s --start-period=10s --retries=5 \
    CMD ["/usr/local/bin/healthcheck.sh"]

ENTRYPOINT ["docker-entrypoint.sh"]
