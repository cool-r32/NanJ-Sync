# 本番用: このフォーク（../server）のソースをそのままビルドする
# ビルドコンテキストはリポジトリルート（docker-compose.yml の context: .. 参照）
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 go build -trimpath -o /monasync ./cmd/monasync

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -g 10001 -S nanjsync \
 && adduser -u 10001 -S -G nanjsync -H -s /sbin/nologin nanjsync \
 && mkdir -p /work/data \
 && chown -R nanjsync:nanjsync /work
ENV TZ=Asia/Tokyo
COPY --from=build /monasync /usr/local/bin/monasync
WORKDIR /work
USER 10001:10001
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8081/healthz >/dev/null 2>&1 || exit 1
ENTRYPOINT ["monasync"]
