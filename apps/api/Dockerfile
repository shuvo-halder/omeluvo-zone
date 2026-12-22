# syntax=docker/dockerfile:1
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
# Phase 0 has no external dependencies; this is a no-op but keeps the
# layer cache correct once dependencies appear.
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

FROM alpine:3.20
RUN apk add --no-cache ca-certificates \
    && addgroup -S omeluvo \
    && adduser -S -G omeluvo omeluvo
COPY --from=build /out/api /usr/local/bin/api
USER omeluvo
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/api"]
