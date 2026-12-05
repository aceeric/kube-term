# syntax=docker/dockerfile:1
#
# Web terminal, increment 1: ttyd + kubectl + helm on Alpine.
#
# Build with the Taskfile (tags ghcr.io/aceeric/kube-term:latest, no push):
#   task image
#   task image KUBECTL_VERSION=1.35     # recommended: match your cluster's minor
# Or directly:
#   docker build -t ghcr.io/aceeric/kube-term:latest --build-arg KUBECTL_VERSION=1.35 .

ARG ALPINE_VERSION=3.24

# ---------------------------------------------------------------------------
# Stage 1: download and verify tools. git, curl and coreutils stay here and
# never reach the final image.
# ---------------------------------------------------------------------------
FROM docker.io/library/alpine:${ALPINE_VERSION} AS tools

RUN apk add --no-cache bash coreutils curl git

# Empty means "newest stable". "X.Y" means newest patch of that minor.
ARG KUBECTL_VERSION=""
ARG HELM_VERSION=""
ARG TTYD_VERSION=""

COPY tools.d/ /tools.d/
RUN set -e; for f in /tools.d/[0-9]*.sh; do bash "$f"; done

# ---------------------------------------------------------------------------
# Stage 2: runtime image.
# ---------------------------------------------------------------------------
FROM docker.io/library/alpine:${ALPINE_VERSION}

# bash            the interactive shell (heredocs, completion)
# bash-completion tab completion for kubectl/helm
# ca-certificates so helm can pull charts from https repositories
# tini            PID 1: forwards signals and reaps exited shells
RUN apk add --no-cache bash bash-completion ca-certificates tini \
 && adduser -D -u 1000 -h /home/terminal -s /bin/bash terminal

COPY --from=tools /opt/tools/bin/ /usr/local/bin/
COPY rootfs/ /
COPY --chmod=0755 entrypoint.sh /usr/local/bin/entrypoint.sh

USER 1000:1000
WORKDIR /home/terminal
ENV HOME=/home/terminal
EXPOSE 7681

ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/entrypoint.sh"]
