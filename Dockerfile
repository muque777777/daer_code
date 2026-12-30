ARG GO_IMAGE=golang:1.25.5-alpine
ARG ALPINE_IMAGE=alpine:3.22
ARG GOPROXY=https://proxy.golang.org,direct

FROM ${GO_IMAGE} AS build
ARG GOPROXY
ENV GOPROXY=${GOPROXY}
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/daer ./cmd/daer

FROM ${ALPINE_IMAGE}
RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -g 10001 -S daer \
    && adduser -u 10001 -S -D -H -G daer daer \
    && mkdir -p /data/voice /data/media \
    && chown -R daer:daer /data

COPY --from=build /out/daer /usr/local/bin/daer

USER daer
WORKDIR /app
EXPOSE 8080 8081 8082 8083
STOPSIGNAL SIGTERM
ENTRYPOINT ["/usr/local/bin/daer"]
CMD ["-mode", "all"]
