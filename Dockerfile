# Pogo 单容器基座：Web/Agent、内置 Skill 运行依赖和通用Skill沙箱。
# Ghidra/CAPA/YARA 等领域程序由上传的Skill包提供，不编入基座镜像。
# pogo-skill-runner 是每次Skill调用使用的短生命周期子进程，不是额外服务。
#
# Build from the root of the public Pogo repository.

# 受管网站的镜像(文件末尾的 web-service-*、web-toolchain-*)用的基础镜像,一律钉摘要。
# 摘要是多架构索引的,arm64 和 amd64 用的是同一行;换基础镜像就改这里,不靠标签漂移。
ARG WEB_DEBIAN_IMAGE=debian:bookworm-slim@sha256:abd67ffcfa541b485a3dff59865ab629aa048a6c613e639d36e7456b0b229241
ARG WEB_GO_IMAGE=golang:1.26-bookworm@sha256:116d58cbd88c1297624acc6e967a060012422bacf9930927e23fb719189c6f36
ARG WEB_NODE_IMAGE=node:24-bookworm-slim@sha256:3638d9a6fe4030bd716be989438248074489337ba3275657f93595428be4fc03
ARG WEB_JRE17_IMAGE=eclipse-temurin:17-jre@sha256:541b08fc7f494edf14e436ff6bfb55767e4a115c87bfc547b8c5de957b58737f
ARG WEB_JRE21_IMAGE=eclipse-temurin:21-jre@sha256:d77e090ae1f6970c047b443c6f0a6c1358b0426d44432bb5a7753408cd43de0d
ARG WEB_MAVEN_IMAGE=maven:3.9-eclipse-temurin-17@sha256:1a352420f7aba21f5ad08df31bab55f74c013fb491f1ae8ab1dd7ff9ed698584
# JDK 21 来自 Debian 13 的官方源;这一行只是拿它当 Debian 13 用,里面的 Python 用不到。
ARG WEB_JDK21_IMAGE=python:3.13-slim@sha256:e48f59cdba69a3cbd9ed2cf0f348d90d45a8d350d98134cf1070bc106ee9ed90

# ---- Stage 1: Web UI(BUILDPLATFORM=native,vite 产物与架构无关)----
FROM --platform=$BUILDPLATFORM node:24-bookworm-slim AS ui
WORKDIR /ui
COPY ./web/ui/package.json ./web/ui/package-lock.json ./
RUN npm ci
COPY ./web/ui/ ./
RUN npm run build

# ---- Stage 2: pogo 二进制(native 构建机 + Go 交叉编译到目标架构)----
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
ARG TARGETARCH
WORKDIR /src
COPY ./go.mod ./go.sum ./
RUN go mod download
COPY ./ ./
# CRLF armor: a Windows checkout (or a git operation resetting tracked files)
# hands us scripts whose shebangs read "...python3\r" — the kernel then
# ENOENTs the interpreter and every skill script dies with 127. Whatever the
# working tree says, what gets embedded is LF.
RUN find ./skills/builtin -type f -exec sed -i 's/\r$//' {} +
# web 的 embed 要求 dist 在编译前就位
COPY --from=ui /ui/dist ./web/ui/dist
# Release builds pass --build-arg POGO_VERSION=v26.12.1-rc.1 (the day of the build, Beijing time, and which build of that day it is) --build-arg POGO_COMMIT=$(git rev-parse HEAD) --build-arg POGO_BUILT_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)
# Verify the image with pogo -version. Keep these ARGs here so version changes
# leave the earlier layers cached.
ARG POGO_VERSION=v1.0.0-dev
ARG POGO_COMMIT=
ARG POGO_BUILT_AT=
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X github.com/yosukeno/pogo/internal/buildinfo.Version=${POGO_VERSION} -X github.com/yosukeno/pogo/internal/buildinfo.Commit=${POGO_COMMIT} -X github.com/yosukeno/pogo/internal/buildinfo.BuiltAt=${POGO_BUILT_AT}" -o /out/pogo .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/pogo-skill-runner ./cmd/pogo-skill-runner
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/pogo-toolprobe ./cmd/toolprobe

# Code 节点的 JavaScript 运行时必须匹配目标架构，不能复制 BUILDPLATFORM
# UI 阶段的 Node。只带解释器，不开放 npm 或在运行时安装依赖。
FROM node:24-bookworm-slim AS code-runtime

# ---- Stage 3: 运行时 ----
FROM debian:bookworm-slim AS pogo-main
# git:checkpoint 影子仓库;bwrap:OS 沙箱(seccomp profile 见 compose);curl:调试。
# file: 校验下载产物和二进制文件类型。
# python venv 固定在 /opt/venv:内置 docs 技能的脚本(docx-info/pdf-info 等)
# shebang 就是这个路径——基座镜像必须自带自己技能的运行时,精简掉 python 的
# 代价是技能脚本全部 127(实测)。pymupdf 是 docs 的 PDF 引擎;numpy/pandas/
# matplotlib 是通用数据分析三件套——agent 现场写 python 做数据工作是基座的
# 正常用法,环境里没有 numpy 只会让它反复撞 ModuleNotFoundError(实测)。
# 国内网络对 deb.debian.org(Fastly CDN)时常 502/超时,构建时可用
#   --build-arg APT_MIRROR=mirrors.tuna.tsinghua.edu.cn
# 换镜像;默认空 = 官方源,行为不变。
ARG APT_MIRROR=
RUN if [ -n "$APT_MIRROR" ]; then \
        sed -i "s|deb.debian.org|${APT_MIRROR}|g" /etc/apt/sources.list.d/debian.sources; \
    fi \
    && apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates git curl bubblewrap file python3 python3-venv libstdc++6 libatomic1 zlib1g \
    && python3 -m venv /opt/venv \
    && /opt/venv/bin/pip install --no-cache-dir pymupdf openpyxl numpy pandas matplotlib \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -m -s /bin/bash pogo
ARG POGO_CLICKHOUSE_CLIENT_VERSION=26.8.25.14
COPY ./scripts/install-network-clients.sh /usr/local/lib/pogo/install-network-clients.sh
COPY ./scripts/clickhouse-client-compat /usr/local/lib/pogo/clickhouse-client-compat
RUN POGO_CLICKHOUSE_CLIENT_VERSION="$POGO_CLICKHOUSE_CLIENT_VERSION" \
    sh /usr/local/lib/pogo/install-network-clients.sh
# Word 的生成、扩写及批量修改使用 python-docx；在构建阶段预装，
# Agent 可直接使用只读的公共 Python 环境，无需现场 pip 安装。
RUN /opt/venv/bin/pip install --no-cache-dir 'python-docx>=1.2,<2'
# 会话终端和 Agent 共用的离线压缩、解压工具。
RUN apt-get update && apt-get install -y --no-install-recommends zip unzip \
    && rm -rf /var/lib/apt/lists/*
# Same-origin browser speech assets. Use POGO_DIVE_ASR=0 for an offline
# build and mount the output of scripts/dive-asr.py read-only at this path.
ARG POGO_DIVE_ASR=1
COPY ./scripts/dive-asr.py ./scripts/dive-asr-NOTICE.txt /usr/local/lib/pogo/
RUN if [ "$POGO_DIVE_ASR" = 1 ]; then python3 /usr/local/lib/pogo/dive-asr.py /opt/pogo-dive-asr; fi
COPY --from=build /out/pogo /usr/local/bin/pogo
COPY --from=build /out/pogo-skill-runner /usr/local/bin/pogo-skill-runner
COPY --from=build /out/pogo-toolprobe /usr/local/bin/pogo-toolprobe
COPY --from=code-runtime /usr/local/bin/node /usr/local/bin/node
ENV PATH="/opt/venv/bin:$PATH" LANG=C.UTF-8

# 预置 $HOME/.pogo 并归 pogo:compose 会把 providers.json bind 到这里,而
# Docker 为 bind 目标自动补建的路径属主是 root——不预置的话,全新 named
# volume 里的 .pogo 会是 root 属主,sessions/memory 全部建不出来(实测)。
RUN install -d -o pogo -g pogo /home/pogo/.pogo \
    && install -d -m 0700 -o pogo -g pogo /var/lib/pogo-skills

# 会话/记忆/偏好都落在 $HOME/.pogo 下,compose 用 named volume 保住它们。
ENV HOME=/home/pogo
USER pogo
WORKDIR /home/pogo
EXPOSE 7777
ENTRYPOINT ["pogo"]
CMD ["-h"]

# Opt-in website release targets. The last stage below keeps the historical
# default image unchanged; select these targets explicitly when packaging.
FROM --platform=$BUILDPLATFORM ${WEB_GO_IMAGE} AS web-service-build
ARG TARGETARCH
WORKDIR /src
COPY ./go.mod ./go.sum ./
RUN go mod download
COPY ./ ./
ARG POGO_VERSION=v1.0.0-dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/yosukeno/pogo/internal/buildinfo.Version=${POGO_VERSION}" \
    -o /out/ ./cmd/pogo-web-gateway ./cmd/pogo-web-runner ./cmd/pogo-web-deps ./cmd/pogo-web-egress

FROM ${WEB_DEBIAN_IMAGE} AS web-service-control
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

# A gateway or runner exits when it is given an option it does not know, so the
# label lists the options that earlier releases did not have. The preflight
# (w_deploy/managed-web/preflight.py) passes none that the image does not list.
FROM web-service-control AS web-service-gateway
COPY --from=web-service-build /out/pogo-web-gateway /usr/local/bin/pogo-web-gateway
LABEL io.pogo.web.component="gateway" io.pogo.web.options="website-pool"
USER 1000:1000
ARG POGO_VERSION=v1.0.0-dev
LABEL io.pogo.component="web-gateway" io.pogo.version="${POGO_VERSION}"
ENTRYPOINT ["pogo-web-gateway"]

FROM web-service-control AS web-service-runner
COPY --from=web-service-build /out/pogo-web-runner /usr/local/bin/pogo-web-runner
LABEL io.pogo.web.component="runner" io.pogo.web.options="website-pool profiles-file build-concurrency build-cpus build-memory-mib build-seconds build-disk-mib build-cache-mib build-source-mib build-source-files dependencies-volume dependency-proxy build-pool egress-gateway egress-admin"
USER 0:0
ARG POGO_VERSION=v1.0.0-dev
LABEL io.pogo.component="web-runner" io.pogo.version="${POGO_VERSION}"
ENTRYPOINT ["pogo-web-runner"]

# The dependency proxy needs nothing but the certificates of public authorities.
# Its label lists every option: no earlier release has it.
FROM web-service-control AS web-service-deps
COPY --from=web-service-build /out/pogo-web-deps /usr/local/bin/pogo-web-deps
LABEL io.pogo.web.component="deps" io.pogo.web.options="admin-listen admin-token-file ca-file cache-mib forbid fresh healthcheck listen max-file-mib seed-dir state-dir version"
USER 1000:1000
ARG POGO_VERSION=v1.0.0-dev
LABEL io.pogo.component="web-deps" io.pogo.version="${POGO_VERSION}"
ENTRYPOINT ["pogo-web-deps"]

# The egress gateway (docs/design/web-services-egress.md). It runs with no
# capability at all; the runner sets it up with a short container of this image
# that joins its network namespace with NET_ADMIN, which is what iptables and
# iproute2 are here for. Its label lists every option: no earlier release has it.
FROM web-service-control AS web-service-egress
RUN apt-get update && apt-get install -y --no-install-recommends iptables iproute2 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=web-service-build /out/pogo-web-egress /usr/local/bin/pogo-web-egress
LABEL io.pogo.web.component="egress" io.pogo.web.options="admin-listen admin-token-file state-dir website-pool forbid dns max-connections max-per-service dial-timeout log-days log-mib proxy-listen dns-listen healthcheck version"
USER 1000:1000
ARG POGO_VERSION=v1.0.0-dev
LABEL io.pogo.component="web-egress" io.pogo.version="${POGO_VERSION}"
ENTRYPOINT ["pogo-web-egress"]

# Standard library only: no pip/npm installation or build step at run time.
# The runner pins the resulting image digest and overrides entrypoint/user;
# its root supervisor drops the application to UID/GID 1000 before execution.
# Go services run in this image too: what they start is their build result.
# It has no io.pogo.web.version for that reason (see webservice/registry.go).
FROM ${WEB_DEBIAN_IMAGE} AS web-service-python-base
RUN apt-get update && apt-get install -y --no-install-recommends python3 \
    && rm -rf /var/lib/apt/lists/*

FROM web-service-python-base AS web-service-python
LABEL io.pogo.web.profile="python-web" io.pogo.web.python="/usr/bin/python3"
USER 1000:1000
ENTRYPOINT ["/usr/bin/python3"]
CMD ["--version"]

# Node applications use the same trusted Python supervisor and, on the older
# network layout, inherit the same Linux seccomp outbound-network filter as
# Python applications. Only the Node binary is copied: npm installation/builds
# are not part of this runtime profile.
FROM ${WEB_NODE_IMAGE} AS web-node

FROM web-service-python-base AS web-service-node
RUN apt-get update && apt-get install -y --no-install-recommends libstdc++6 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=web-node /usr/local/bin/node /usr/local/bin/node
LABEL io.pogo.web.profile="node-web" io.pogo.web.version="24" io.pogo.web.node="/usr/local/bin/node" io.pogo.web.python="/usr/bin/python3"
USER 1000:1000
ENTRYPOINT ["/usr/local/bin/node"]
CMD ["--version"]

# Java services: the supervisor's Python and a JRE. Without fontconfig whatever
# draws text (spreadsheet exports, captchas) fails. The JVM takes its home
# directory from the account, not from HOME.
FROM ${WEB_JRE17_IMAGE} AS web-jre17
FROM ${WEB_JRE21_IMAGE} AS web-jre21

FROM web-service-python-base AS web-service-java-base
RUN apt-get update && apt-get install -y --no-install-recommends fontconfig \
    && rm -rf /var/lib/apt/lists/* \
    && echo 'app:x:1000:1000::/tmp:/usr/sbin/nologin' >> /etc/passwd && echo 'app:x:1000:' >> /etc/group \
    && ln -s /opt/java/openjdk/bin/java /usr/local/bin/java
ENV LANG=C.UTF-8 JAVA_HOME=/opt/java/openjdk
LABEL io.pogo.web.profile="java-web" io.pogo.web.java="/opt/java/openjdk/bin/java" io.pogo.web.python="/usr/bin/python3"
USER 1000:1000
ENTRYPOINT ["/opt/java/openjdk/bin/java"]
CMD ["-version"]

FROM web-service-java-base AS web-service-java17
COPY --from=web-jre17 /opt/java/openjdk /opt/java/openjdk
LABEL io.pogo.web.version="17"

FROM web-service-java-base AS web-service-java21
COPY --from=web-jre21 /opt/java/openjdk /opt/java/openjdk
LABEL io.pogo.web.version="21"

# Toolchains: what a build step runs in. The runner overrides user, entrypoint
# and the cache directories, mounts the root read-only and gives no network
# (webservice/build_toolchain.go). None of them may carry io.pogo.web.profile,
# which says that a service can run in an image. The account for UID 1000 has
# /tmp as its home: Java and others ask the account, not HOME, and would
# otherwise use a directory named "?" inside the project.
FROM ${WEB_GO_IMAGE} AS web-toolchain-go
RUN echo 'build:x:1000:1000::/tmp:/bin/sh' >> /etc/passwd && echo 'build:x:1000:' >> /etc/group
LABEL io.pogo.web.toolchain="go" io.pogo.web.version="1.26"
USER 1000:1000

FROM ${WEB_MAVEN_IMAGE} AS web-maven

FROM web-maven AS web-toolchain-java17
RUN sed -i '/^[^:]*:[^:]*:1000:/d' /etc/passwd /etc/group \
    && echo 'build:x:1000:1000::/tmp:/bin/sh' >> /etc/passwd && echo 'build:x:1000:' >> /etc/group
LABEL io.pogo.web.toolchain="java" io.pogo.web.version="17"
USER 1000:1000
ENTRYPOINT ["mvn"]

FROM ${WEB_JDK21_IMAGE} AS web-toolchain-java21
RUN apt-get update && apt-get install -y --no-install-recommends openjdk-21-jdk-headless ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /opt/java && ln -s /usr/lib/jvm/java-21-openjdk-* /opt/java/openjdk \
    && ln -s /usr/share/maven/bin/mvn /usr/bin/mvn \
    && echo 'build:x:1000:1000::/tmp:/bin/sh' >> /etc/passwd && echo 'build:x:1000:' >> /etc/group
COPY --from=web-maven /usr/share/maven /usr/share/maven
ENV LANG=C.UTF-8 JAVA_HOME=/opt/java/openjdk MAVEN_HOME=/usr/share/maven PATH=/opt/java/openjdk/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
LABEL io.pogo.web.toolchain="java" io.pogo.web.version="21"
USER 1000:1000
ENTRYPOINT ["mvn"]

# npm is the one Node brings. pnpm is one version, checked against the digest
# that the npm registry published for it. Left alone it would fetch whatever
# version a project's packageManager field names, and fail without a network.
FROM ${WEB_NODE_IMAGE} AS web-toolchain-node
ARG PNPM_VERSION=10.34.9
ARG PNPM_SHA512=f49b5a8ea0fdedb44bb3c0c1d6575092a53c2950d95b7ad15df11f17974877a2de3a01c07e934e9b28ce716e51c09a94962c7306d09be2e1e4b18a8c8762fd32
RUN cd /tmp && npm pack --silent "pnpm@${PNPM_VERSION}" && echo "${PNPM_SHA512}  pnpm-${PNPM_VERSION}.tgz" | sha512sum -c - \
    && npm install --global --ignore-scripts --no-audit --no-fund --no-update-notifier "./pnpm-${PNPM_VERSION}.tgz" \
    && rm -rf "/tmp/pnpm-${PNPM_VERSION}.tgz" /root/.npm /tmp/node-compile-cache /usr/local/bin/pnpm /usr/local/bin/pnpx \
    && printf '%s\n' '#!/bin/sh' 'export npm_config_manage_package_manager_versions=false' \
        'exec node /usr/local/lib/node_modules/pnpm/bin/pnpm.cjs "$@"' > /usr/local/bin/pnpm && chmod 0755 /usr/local/bin/pnpm \
    && sed -i '/^[^:]*:[^:]*:1000:/d' /etc/passwd /etc/group \
    && echo 'build:x:1000:1000::/tmp:/bin/sh' >> /etc/passwd && echo 'build:x:1000:' >> /etc/group
LABEL io.pogo.web.toolchain="node" io.pogo.web.version="24"
USER 1000:1000

# The same interpreter as the run image: compiled wheels have to fit it.
FROM web-service-python-base AS web-toolchain-python
RUN apt-get update && apt-get install -y --no-install-recommends python3-pip ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && echo 'build:x:1000:1000::/tmp:/bin/sh' >> /etc/passwd && echo 'build:x:1000:' >> /etc/group
LABEL io.pogo.web.toolchain="python" io.pogo.web.version="3.11"
USER 1000:1000
ENTRYPOINT ["/usr/bin/python3"]

# `docker build .` remains the original Pogo main image.
FROM pogo-main AS release
ARG POGO_VERSION=v1.0.0-dev
LABEL io.pogo.component="app" io.pogo.version="${POGO_VERSION}"
