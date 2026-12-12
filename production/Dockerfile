# 本番用: このフォーク（../server）のソースをそのままビルドする
# ビルドコンテキストはリポジトリルート（docker-compose.yml の context: .. 参照）
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 go build -trimpath -o /monasync ./cmd/monasync

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
ENV TZ=Asia/Tokyo
COPY --from=build /monasync /usr/local/bin/monasync
WORKDIR /work
ENTRYPOINT ["monasync"]
