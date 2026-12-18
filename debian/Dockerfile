FROM ghcr.io/foundriesio/debuild-go-min:trixie-go1.26 AS builder

# Provides dh-sequence-bash-completion, which this image lacks
RUN apt-get update && apt-get install -y --no-install-recommends bash-completion \
 && rm -rf /var/lib/apt/lists/*

RUN useradd -m -u 1000 -s /bin/bash builder && mkdir /src && chown builder /src

COPY --chown=builder / /src/fioup

USER builder
RUN \
    cd /src/fioup && debuild -us -uc

FROM scratch
COPY --from=builder /src/*.deb /
