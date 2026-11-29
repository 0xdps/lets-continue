#!/usr/bin/env bash
# Builds the letscontinue helper exactly the way it is built for the LetsContinue extension.
#
#   scripts/build-lc.sh <arm64|amd64> <version> <output-file>
#
# The build is reproducible: the same source, Go toolchain (pinned in go.mod) and version give a
# byte-identical binary on any machine. That is what lets anyone check that the helper inside the
# extension was built from this source. Do not add flags here without keeping that true.
set -euo pipefail

arch="${1:?usage: build-lc.sh <arm64|amd64> <version> <output-file>}"
version="${2:?version, for example 0.1.0}"
out="${3:?output file}"

case "$arch" in
  arm64 | amd64) ;;
  *) echo "arch must be arm64 or amd64" >&2; exit 2 ;;
esac

# The output path may be relative to where this was run from; build from the agent directory.
mkdir -p "$(dirname "$out")"
out="$(cd "$(dirname "$out")" && pwd)/$(basename "$out")"
cd "$(dirname "$0")/.."
CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" GOFLAGS=-mod=readonly \
  go build -trimpath -buildvcs=false \
  -ldflags "-s -w -buildid= -X main.version=${version}" \
  -o "$out" ./cmd/letscontinue
