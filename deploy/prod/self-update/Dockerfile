# Self-updater image for the production stack, built on the host:
#   docker compose --profile self-update build self-updater
FROM docker:28-cli
RUN apk add --no-cache bash curl jq coreutils
COPY update.sh /usr/local/bin/cmo-update
RUN chmod 0755 /usr/local/bin/cmo-update
ENTRYPOINT ["/usr/local/bin/cmo-update"]
CMD ["loop"]
