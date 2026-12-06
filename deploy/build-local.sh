#!/bin/sh
# 本机构建：编译二进制 + 基于上游镜像做薄层（不联网拉 Go 工具链）
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
BASE_IMAGE="${BASE_IMAGE:-ghcr.io/basketikun/CHATGPT2API:2.1.0}"   # 按实际上游镜像名填写
IMAGE="${IMAGE:-local/CHATGPT2API:email-import}"
BUILD_DIR="$ROOT/.build"

mkdir -p "$BUILD_DIR"
cd "$ROOT"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOFLAGS=-mod=mod \
  go build -trimpath -ldflags="-s -w" -o "$BUILD_DIR/app" .

cat > "$BUILD_DIR/Dockerfile" <<DOCKER
FROM $BASE_IMAGE
COPY app ./
COPY web ./web
CMD ["./app"]
DOCKER

mkdir -p "$BUILD_DIR/web" && cp -r web/. "$BUILD_DIR/web/"
docker build -q -t "$IMAGE" -f "$BUILD_DIR/Dockerfile" "$BUILD_DIR"
echo "built: $IMAGE"
