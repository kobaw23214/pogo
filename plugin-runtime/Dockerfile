# syntax=docker/dockerfile:1
FROM node:24-trixie-slim@sha256:dba4ec110a0d6a2f5c030319586a231e634325e344b80577e25f9cbf303aa6f7 AS deps
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --ignore-scripts --no-audit --no-fund && npm cache clean --force
ARG APT_MIRROR=
RUN if [ -n "$APT_MIRROR" ]; then sed -i "s|deb.debian.org|$APT_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi \
    && apt-get -o Acquire::Retries=3 update \
    && apt-get -o Acquire::Retries=3 install -y --no-install-recommends bubblewrap ffmpeg ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -m 0700 -o node -g node /run/pogo-plugins /var/lib/pogo-plugins
# Keep the pinned community plugin available during disconnected installs.
ADD --checksum=sha256:2118585b5d8b239ddcd055392a5d0ed675a0321a2e8806a30aa78ef7d8f5ad72 --chmod=0444 https://registry.npmjs.org/dsh-video-lens/-/dsh-video-lens-0.3.2.tgz /app/video.tgz
FROM deps AS runtime
LABEL io.pogo.version="0.2.1" io.pogo.component="plugin-runtime" org.opencontainers.image.version="0.2.1"
# FFmpeg otherwise sizes every decoder/filter/encoder thread pool for the
# host CPU count, even when Docker limits the container to a few CPUs.
RUN printf '%s\n' '#!/bin/sh' 'exec /usr/bin/ffmpeg -cpucount 2 "$@"' > /usr/local/bin/ffmpeg \
    && chmod 0755 /usr/local/bin/ffmpeg
COPY *.mjs ./
USER 1000:1000
ENTRYPOINT ["node","/app/server.mjs"]
