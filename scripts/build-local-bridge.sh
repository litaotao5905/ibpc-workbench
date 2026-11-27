#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p bridge-bin
staging=$(mktemp -d bridge-bin/.build.XXXXXX)
trap 'rm -rf -- "$staging"' EXIT
for os in darwin linux windows; do
  for arch in arm64 amd64; do
    name="ibpc-local-bridge-$os-$arch"
    if [[ $os == windows ]]; then name+=.exe; fi
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -o "$staging/$name" ./cmd/ibpc-local-bridge
    mv -f -- "$staging/$name" "bridge-bin/$name"
    printf '%s\n' "bridge-bin/$name"
  done
done
