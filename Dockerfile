# UI: Svelte + Tailwind, built to internal/server/ui/dist (go:embed picks it up).
# Node lives only in this stage; the final image stays distroless.
FROM node:24-alpine AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/internal/server/ui/dist ./internal/server/ui/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/pipozzz/flotila/internal/server.Version=${VERSION}" -o /flotila ./cmd/flotila

FROM gcr.io/distroless/static:nonroot
COPY --from=build /flotila /flotila
EXPOSE 8080
ENTRYPOINT ["/flotila"]
