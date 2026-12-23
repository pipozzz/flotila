# flotila's demo app: a static Go binary in a distroless image.
# Build stages run on the build host and cross-compile (multi-platform
# builds without QEMU).
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /hello .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /hello /hello
EXPOSE 8080 9090
USER nonroot
# flotila's service, cron and release commands replace the CMD only:
# [worker], [cleanup], [migrate].
ENTRYPOINT ["/hello"]
CMD ["web"]
