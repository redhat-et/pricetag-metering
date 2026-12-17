FROM golang:1.26.12-alpine@sha256:d34389256c71ba781b9caf896befc399bc5327885fe91de8d3edf449a6c04b2c AS builder

ENV GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# No GOARCH pin: build for the host platform. OpenShift BuildConfig nodes are
# amd64 so cluster images are unchanged, while podman builds on ARM hosts
# (for example Apple Silicon) produce a native binary instead of an
# amd64 one that only runs under emulation. When building on one platform
# for another, pass --platform explicitly (for example
# `podman build --platform linux/amd64` before pushing to a cluster
# registry) rather than restoring a pin here.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /metering-service ./cmd

FROM registry.access.redhat.com/ubi9/ubi-minimal:9.9@sha256:8f9823218c47955ba8bb32eb9840a3c0ee5c95a026f301cc96d041afa9fec411

# UBI 9.9 still ships libzstd 1.5.5-1.el9. Pin the fixed release from the
# UBI repos until the base image refreshes.
# Mini's standalone source builder scans single-line Dockerfile instructions.
RUN microdnf upgrade -y libzstd-1.5.5-1.el9_9.1 && microdnf clean all && rpm -q libzstd && test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' libzstd)" = "1.5.5-1.el9_9.1"

LABEL io.enmaas.pricetag.model-catalog-source="standalone-file"

WORKDIR /
COPY --from=builder /metering-service /metering-service
USER 1001

ENTRYPOINT ["/metering-service"]
