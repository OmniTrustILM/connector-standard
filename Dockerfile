FROM --platform=$BUILDPLATFORM golang:1.27@sha256:7e640138cb2c2135ae4b584f492baf015bcb1430e1442a115ea4cb88fa6e6e43 AS build
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/connector-check ./cmd/connector-check

# Helm is built from its pinned release commit with the Go release that has the
# current standard library fixes and a fixed golang.org/x/net, rather than taken
# as the prebuilt binary.
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:7e640138cb2c2135ae4b584f492baf015bcb1430e1442a115ea4cb88fa6e6e43 AS helm
ARG TARGETOS=linux
ARG TARGETARCH
ARG HELM_VERSION=v4.3.3
ARG HELM_COMMIT=cd79a8946f4c14b5c153fe988f14d0b2fe32f11c
ENV GOTOOLCHAIN=go1.27.5
WORKDIR /src
COPY patches/helm-x-net.patch /helm-x-net.patch
RUN git -c advice.detachedHead=false clone --quiet --depth 1 --branch "${HELM_VERSION}" https://github.com/helm/helm.git . \
    && test "$(git rev-parse HEAD)" = "${HELM_COMMIT}" \
    && git apply /helm-x-net.patch
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w \
      -X helm.sh/helm/v4/internal/version.version=${HELM_VERSION} \
      -X helm.sh/helm/v4/internal/version.gitCommit=${HELM_COMMIT} \
      -X helm.sh/helm/v4/internal/version.gitTreeState=dirty" \
    -o /helm ./cmd/helm

# release-manifest reads the repository with git, which connector-check runs
# without system or user configuration.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
RUN apk upgrade --no-cache && apk add --no-cache git
COPY --from=helm /helm /usr/local/bin/helm
COPY --from=build /out/connector-check /usr/local/bin/connector-check
ENV HOME=/tmp \
    HELM_CACHE_HOME=/tmp/helm/cache \
    HELM_CONFIG_HOME=/tmp/helm/config \
    HELM_DATA_HOME=/tmp/helm/data
USER 65532:65532
ENTRYPOINT ["connector-check"]
