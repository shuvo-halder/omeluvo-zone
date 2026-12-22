# syntax=docker/dockerfile:1
# NOTE: the agent normally runs directly on the customer's VPS (it will
# manage Docker in Phase 1). This image is for local testing only.
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/agent ./cmd/agent

FROM alpine:3.20
RUN apk add --no-cache ca-certificates \
    && addgroup -S omeluvo \
    && adduser -S -G omeluvo omeluvo
COPY --from=build /out/agent /usr/local/bin/agent
USER omeluvo
ENTRYPOINT ["/usr/local/bin/agent"]
