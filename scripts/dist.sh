#!/usr/bin/env bash
# 交叉编译各平台发行包。前端需要先构建好（make web）。
set -euo pipefail
VERSION="${1:-dev}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/dist"
mkdir -p "$OUT"
if [ ! -f "$ROOT/server/internal/webui/dist/index.html" ]; then
  echo "前端还没构建，请先运行 make web" >&2
  exit 1
fi
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os="${target%/*}"; arch="${target#*/}"
  name="dbollo-${VERSION}-${os}-${arch}"
  ext=""; [ "$os" = windows ] && ext=".exe"
  stage="$(mktemp -d)"
  echo "building $name"
  (cd "$ROOT/server" && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o "$stage/$name/dbollo$ext" ./cmd/dbollo)
  cp "$ROOT/README.md" "$ROOT/LICENSE" "$stage/$name/"
  if [ "$os" = windows ]; then
    (cd "$stage" && zip -qr "$OUT/$name.zip" "$name")
  else
    tar -C "$stage" -czf "$OUT/$name.tar.gz" "$name"
  fi
  rm -rf "$stage"
done
(cd "$OUT" && sha256sum dbollo-${VERSION}-* > SHA256SUMS)
echo "done: $OUT"
