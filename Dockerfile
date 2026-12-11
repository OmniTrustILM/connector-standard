FROM --platform=$BUILDPLATFORM golang:1.27@sha256:a9a48511c94092783cd3f8021dc1588e1a8c38c7a1a1365dc14014785c9da7bc AS build
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w" -o /out/connector-check ./cmd/connector-check

# Helm is built from its pinned release commit with the Go release that has the
# current standard library fixes, rather than taken as the prebuilt binary.
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:a9a48511c94092783cd3f8021dc1588e1a8c38c7a1a1365dc14014785c9da7bc AS helm
ARG TARGETOS=linux
ARG TARGETARCH
ARG HELM_VERSION=v4.3.3
ARG HELM_COMMIT=cd79a8946f4c14b5c153fe988f14d0b2fe32f11c
ENV GOTOOLCHAIN=go1.27.5
WORKDIR /src
RUN git -c advice.detachedHead=false clone --quiet --depth 1 --branch "${HELM_VERSION}" https://github.com/helm/helm.git . \
    && test "$(git rev-parse HEAD)" = "${HELM_COMMIT}"
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w \
      -X helm.sh/helm/v4/internal/version.version=${HELM_VERSION} \
      -X helm.sh/helm/v4/internal/version.gitCommit=${HELM_COMMIT} \
      -X helm.sh/helm/v4/internal/version.gitTreeState=clean" \
    -o /helm ./cmd/helm

FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=helm /helm /usr/local/bin/helm
COPY --from=build /out/connector-check /usr/local/bin/connector-check
ENV HELM_CACHE_HOME=/tmp/helm/cache \
    HELM_CONFIG_HOME=/tmp/helm/config \
    HELM_DATA_HOME=/tmp/helm/data
USER nonroot
ENTRYPOINT ["connector-check"]
