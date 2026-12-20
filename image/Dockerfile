# syntax=docker/dockerfile:1
#
# kube-term: ttyd + kubectl + helm + k9s on Alpine, plus kube-term-front (the Go
# login/proxy component, from cmd/). One image for the front, the single-pod
# terminal and per-session pods. The build context is this directory (image/).
#
# Build with the Taskfile (tags ghcr.io/aceeric/kube-term:latest, no push):
#   task image
#   task image KUBECTL_VERSION=1.35     # recommended: match your cluster's minor
# Or directly, from the repository root:
#   docker build -t ghcr.io/aceeric/kube-term:latest --build-arg KUBECTL_VERSION=1.35 image

ARG ALPINE_VERSION=3.25.1
ARG GO_VERSION=1.27

# ---------------------------------------------------------------------------
# Stage 1: download and verify tools. git, curl and coreutils stay here and
# never reach the final image.
# ---------------------------------------------------------------------------
FROM docker.io/library/alpine:${ALPINE_VERSION} AS tools

RUN apk add --no-cache bash coreutils curl git jq yq

# Empty means "newest stable". "X.Y" means newest patch of that minor.
ARG KUBECTL_VERSION=""
ARG HELM_VERSION=""
ARG TTYD_VERSION=""
ARG K9S_VERSION=""

COPY tools.d/ /tools.d/
RUN set -e; for f in /tools.d/[0-9]*.sh; do bash "$f"; done

# ---------------------------------------------------------------------------
# Stage 2: build kube-term-front (standard library only: no module downloads).
# The tests run here too, so a failing test fails the image build.
# ---------------------------------------------------------------------------
# Runs on the build machine's platform and cross-compiles for the target one,
# so a multi-arch build (task image-push) tests and compiles natively instead
# of under emulation.
FROM --platform=$BUILDPLATFORM docker.io/library/golang:${GO_VERSION}-alpine AS front

ARG TARGETOS
ARG TARGETARCH
ENV CGO_ENABLED=0
WORKDIR /src
COPY cmd/ ./
RUN go vet ./... && go test ./... \
 && if [ -n "$TARGETARCH" ]; then export GOOS="$TARGETOS" GOARCH="$TARGETARCH"; fi \
 && go build -trimpath -ldflags="-s -w" -o /out/kube-term-front .

# ---------------------------------------------------------------------------
# Stage 3: runtime image.
# ---------------------------------------------------------------------------
FROM docker.io/library/alpine:${ALPINE_VERSION}

# bash            the interactive shell (heredocs, completion)
# bash-completion tab completion for kubectl/helm
# ca-certificates so helm can pull charts from https repositories
# tini            PID 1: forwards signals and reaps exited shells
# curl, openssl   for users: HTTP checks, certificate inspection
RUN apk add --no-cache bash bash-completion ca-certificates tini curl openssl \
 && adduser -D -u 1000 -h /home/terminal -s /bin/bash terminal

COPY --from=tools /opt/tools/bin/ /usr/local/bin/
COPY --from=tools /opt/tools/share/ /usr/local/share/
COPY --from=front /out/kube-term-front /usr/local/bin/kube-term-front
COPY rootfs/ /
COPY --chmod=0755 entrypoint.sh /usr/local/bin/entrypoint.sh
COPY --chmod=0755 bin/ /usr/local/bin/

USER 1000:1000
WORKDIR /home/terminal
ENV HOME=/home/terminal
EXPOSE 8080

ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/entrypoint.sh"]
