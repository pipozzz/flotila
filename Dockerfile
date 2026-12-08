FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /flotila ./cmd/flotila

FROM gcr.io/distroless/static:nonroot
COPY --from=build /flotila /flotila
EXPOSE 8080
ENTRYPOINT ["/flotila"]
