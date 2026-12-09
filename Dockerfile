FROM --platform=$BUILDPLATFORM golang:1.27@sha256:a9a48511c94092783cd3f8021dc1588e1a8c38c7a1a1365dc14014785c9da7bc AS build
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w" -o /out/connector-check ./cmd/connector-check

FROM --platform=$BUILDPLATFORM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc AS helm
ARG TARGETARCH
ARG HELM_VERSION=v4.3.3
ARG HELM_SHA256_AMD64=6cdf79e68da335e67f615c89c9ff090ff4733dbfef5ee8fd5f93ffbdd7460656
ARG HELM_SHA256_ARM64=4df87b2eb63600185b960efb3eb16524e4cc50a0165555943639fae4ca462637
RUN set -eu; \
    case "${TARGETARCH}" in \
      amd64) sha="${HELM_SHA256_AMD64}" ;; \
      arm64) sha="${HELM_SHA256_ARM64}" ;; \
      *) echo "unsupported architecture ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    archive="helm-${HELM_VERSION}-linux-${TARGETARCH}.tar.gz"; \
    wget -q "https://get.helm.sh/${archive}"; \
    echo "${sha}  ${archive}" | sha256sum -c -; \
    tar -xzf "${archive}" "linux-${TARGETARCH}/helm"; \
    mv "linux-${TARGETARCH}/helm" /helm

FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=helm /helm /usr/local/bin/helm
COPY --from=build /out/connector-check /usr/local/bin/connector-check
ENV HELM_CACHE_HOME=/tmp/helm/cache \
    HELM_CONFIG_HOME=/tmp/helm/config \
    HELM_DATA_HOME=/tmp/helm/data
USER nonroot
ENTRYPOINT ["connector-check"]
