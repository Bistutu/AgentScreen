#!/usr/bin/env bash
set -euo pipefail

# Master hardware-safe verification runner for AgentScreen (Go + MyGo + Vue 3).
# Runs strictly in mock mode with zero hardware CGVirtualDisplay creation.

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

export AGENTSCREEN_BACKEND=mock
export AGENTSCREEN_ALLOW_REAL_DISPLAY=0

RUN_E2E=0
BUNDLE_APP=""
EVIDENCE_DIR=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --e2e) RUN_E2E=1; shift ;;
    --bundle) BUNDLE_APP="${2:?Missing AgentScreen.app path}"; shift 2 ;;
    --evidence) EVIDENCE_DIR="${2:?Missing evidence directory}"; shift 2 ;;
    --help|-h)
      cat <<'USAGE'
Usage: scripts/run-all-tests.sh [options]
  --e2e                      Run full-stack Playwright E2E regression (headless bridge + frontend/dist)
  --bundle <AgentScreen.app> Run safe static bundle verification against packaged AgentScreen.app
  --evidence <dir>           Save JSON verification reports under <dir>
USAGE
      exit 0
      ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done

if [[ -n "$EVIDENCE_DIR" ]]; then
  mkdir -p "$EVIDENCE_DIR"
  export AGENTSCREEN_EVIDENCE_DIR="$EVIDENCE_DIR"
fi

echo "==> [1/5] Safety & Static Guardrails"
node scripts/verify-safety.mjs ${EVIDENCE_DIR:+"$EVIDENCE_DIR"}

echo "==> [2/5] Go Vet, Race Tests & Coverage"
CGO_ENABLED=0 go vet ./...
AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0 CGO_ENABLED=1 go test -race -cover ./...

echo "==> [3/5] 6-Target Pure-Go Cross-Compilation (CGO_ENABLED=0)"
cross_tmp=$(mktemp -d "${TMPDIR:-/tmp}/agentscreen-cross.XXXXXX")
trap 'rm -rf "$cross_tmp"' EXIT
for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  os="${target%/*}"
  arch="${target#*/}"
  echo "  -> building $os/$arch"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -o "$cross_tmp/agentscreen-${os}-${arch}" ./cmd/agentscreen
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -o "$cross_tmp/pngcheck-${os}-${arch}" ./cmd/pngcheck
done

echo "==> [4/5] Frontend Typecheck, Unit Tests & Build"
npm --prefix frontend run typecheck
npm --prefix frontend run test:unit
npm --prefix frontend run build

echo "==> [5/5] Simulated CLI & Local E2E Tests (--backend mock)"
if [[ -z "${AGENTSCREEN_BIN:-}" ]]; then
  host_os=$(go env GOOS)
  host_arch=$(go env GOARCH)
  AGENTSCREEN_BIN="$cross_tmp/agentscreen-${host_os}-${host_arch}"
  export AGENTSCREEN_BIN
fi
node scripts/verify-cli.mjs ${EVIDENCE_DIR:+"$EVIDENCE_DIR"}
node scripts/verify-local.mjs ${EVIDENCE_DIR:+"$EVIDENCE_DIR"}

if [[ "$RUN_E2E" -eq 1 ]]; then
  echo "==> Optional Full-Stack Playwright E2E Regression"
  node scripts/e2e-regression.mjs
fi

if [[ -n "$BUNDLE_APP" ]]; then
  bundle_out="${EVIDENCE_DIR:-$cross_tmp/bundle-check}"
  mkdir -p "$bundle_out"
  echo "==> Static App Bundle Verification ($BUNDLE_APP)"
  node scripts/verify-bundle.mjs "$bundle_out" "$BUNDLE_APP" --static
fi

echo "ALL SAFE AGENTSCREEN VERIFICATION GATES PASSED."
