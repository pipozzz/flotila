# UI: Svelte + Tailwind, built to internal/server/ui/dist (go:embed picks it up).
# Node lives only in this stage; the final image stays distroless.
# Build stages run on the build host and cross-compile (multi-arch without QEMU).
FROM --platform=$BUILDPLATFORM node:24-alpine AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# The command palette's docs index and the check of web/src/lib/help.js
# (web/docs-index.js) read the docs pages.
COPY docs/guide /src/docs/guide
COPY docs/reference /src/docs/reference
COPY DESIGN.md /src/DESIGN.md
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/internal/server/ui/dist ./internal/server/ui/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X github.com/pipozzz/flotila/internal/server.Version=${VERSION}" -o /flotila ./cmd/flotila

FROM gcr.io/distroless/static:nonroot
COPY --from=build /flotila /flotila
EXPOSE 8080
ENTRYPOINT ["/flotila"]
