#!/bin/bash
set -euo pipefail

# Master hardware-safe verification runner for AgentScreen.
# Runs strictly in mock mode with zero hardware CGVirtualDisplay creation.

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

export AGENTSCREEN_BACKEND=mock
export AGENTSCREEN_ALLOW_REAL_DISPLAY=0

RUN_BENCHMARKS=0
SNAPSHOT_DIR=""
BUNDLE_APP=""
EVIDENCE_DIR=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --benchmarks) RUN_BENCHMARKS=1; shift ;;
    --snapshots) SNAPSHOT_DIR="${2:?Missing snapshot directory}"; shift 2 ;;
    --bundle) BUNDLE_APP="${2:?Missing AgentScreen.app path}"; shift 2 ;;
    --evidence) EVIDENCE_DIR="${2:?Missing evidence directory}"; shift 2 ;;
    --help|-h)
      cat <<'USAGE'
Usage: scripts/run-all-tests.sh [options]
  --benchmarks               Run release-mode baseline-vs-optimized performance benchmarks
  --snapshots <dir>          Render full-window SwiftUI snapshots (Light/Dark x EN/zh-Hans) into <dir>
  --bundle <AgentScreen.app> Run safe static bundle verification against packaged AgentScreen.app
  --evidence <dir>           Save JSON verification reports under <dir>
USAGE
      exit 0
      ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done

scratch="${AGENTSCREEN_SCRATCH_PATH:-$root/.build}"
mkdir -p "$scratch"/{cache,config,security,module-cache,tmp}
export SWIFTPM_MODULECACHE_OVERRIDE="$scratch/module-cache"
export CLANG_MODULE_CACHE_PATH="$scratch/module-cache"
export TMPDIR="$scratch/tmp"

swift_flags=(
  --scratch-path "$scratch"
  --cache-path "$scratch/cache"
  --config-path "$scratch/config"
  --security-path "$scratch/security"
  --manifest-cache local
)
if [[ ${AGENTSCREEN_SWIFTPM_IN_MANAGED_SHELL:-1} == 1 ]]; then
  swift_flags+=(--disable-sandbox)
fi

swift_test_flags=(--enable-swift-testing --disable-xctest --enable-code-coverage)
dev_dir=$(xcode-select -p 2>/dev/null || true)
if [[ "$dev_dir" == "/Library/Developer/CommandLineTools" ]]; then
  clt_fw="$dev_dir/Library/Developer/Frameworks"
  swift_test_flags+=(
    -Xswiftc -F -Xswiftc "$clt_fw"
    -Xswiftc -Xfrontend -Xswiftc -disable-cross-import-overlays
    -Xlinker -F -Xlinker "$clt_fw"
    -Xlinker -rpath -Xlinker "$clt_fw"
  )
fi

if [[ -n "$EVIDENCE_DIR" ]]; then
  mkdir -p "$EVIDENCE_DIR"
  export AGENTSCREEN_EVIDENCE_DIR="$EVIDENCE_DIR"
fi

echo "==> [1/5] Safety & Static Guardrails"
node scripts/verify-safety.mjs ${EVIDENCE_DIR:+"$EVIDENCE_DIR"}

echo "==> [2/5] Swift Build & Swift Testing Suite (with Coverage)"
swift build "${swift_flags[@]}"
if [[ -n "$SNAPSHOT_DIR" ]]; then
  mkdir -p "$SNAPSHOT_DIR"
  AGENTSCREEN_SNAPSHOT_DIR="$SNAPSHOT_DIR" swift test "${swift_flags[@]}" "${swift_test_flags[@]}"
else
  swift test "${swift_flags[@]}" "${swift_test_flags[@]}"
fi

bin_path=$(swift build "${swift_flags[@]}" --show-bin-path)
profdata="$bin_path/codecov/default.profdata"
test_bin="$bin_path/AgentScreenPackageTests.xctest/Contents/MacOS/AgentScreenPackageTests"
if [[ ! -f "$test_bin" ]]; then
  test_bin=$(find "$bin_path" -maxdepth 3 -name "*PackageTests" -type f 2>/dev/null | head -n 1 || true)
fi
if [[ -f "$profdata" && -n "$test_bin" && -f "$test_bin" ]] && xcrun --find llvm-cov >/dev/null 2>&1; then
  echo "==> Swift Code Coverage Summary (DisplayCore & AgentScreenKit)"
  xcrun llvm-cov report "$test_bin" -instr-profile="$profdata" \
    --ignore-filename-regex='\.build/|\.derived/|Tests/|MacRegression\.swift|VirtualDisplayBridge' || true
fi

echo "==> [3/5] Go Cross-Platform Tests (with Race Detector & Coverage)"
(cd "$root/platforms" && go test -race -cover ./...)

echo "==> [4/5] Simulated CLI & Local E2E Tests (--backend mock)"
export AGENTSCREEN_BIN="${AGENTSCREEN_BIN:-$bin_path/agentscreen}"
node scripts/verify-cli.mjs ${EVIDENCE_DIR:+"$EVIDENCE_DIR"}
node scripts/verify-local.mjs ${EVIDENCE_DIR:+"$EVIDENCE_DIR"}

if [[ $RUN_BENCHMARKS == 1 ]]; then
  echo "==> [5/5] Release Performance Benchmarks (Baseline vs Optimized)"
  swift run -c release "${swift_flags[@]}" AgentScreenBenchmarks
else
  echo "==> [5/5] Benchmarks skipped (pass --benchmarks to run release benchmarks)"
fi

if [[ -n "$BUNDLE_APP" ]]; then
  bundle_out="${EVIDENCE_DIR:-$scratch/tmp/bundle-check}"
  mkdir -p "$bundle_out"
  echo "==> Static App Bundle Verification ($BUNDLE_APP)"
  node scripts/verify-bundle.mjs "$bundle_out" "$BUNDLE_APP" --static
fi

echo "ALL SAFE AGENTSCREEN VERIFICATION GATES PASSED."
