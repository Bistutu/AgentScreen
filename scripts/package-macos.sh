#!/bin/bash
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
Usage: scripts/package-macos.sh <output-directory> [options]

Options:
  --version <semver>       Override CFBundleShortVersionString (default: exact git tag or Info.plist)
  --build-number <number>  Override CFBundleVersion (default: GITHUB_RUN_NUMBER or Info.plist)
  --native-only            Build only for the current host architecture instead of universal arm64+x86_64
  --dmg                    Also create a compressed macOS .dmg installer image
  --no-dmg                 Skip .dmg creation (default unless AGENTSCREEN_BUILD_DMG=1)
  -h, --help               Show this help text

Environment variables:
  AGENTSCREEN_VERSION              Same as --version
  AGENTSCREEN_BUILD_NUMBER         Same as --build-number
  AGENTSCREEN_NATIVE_ONLY=1        Same as --native-only
  AGENTSCREEN_BUILD_DMG=1          Same as --dmg
  AGENTSCREEN_SKIP_TESTS=1         Skip running swift test before packaging
  AGENTSCREEN_SIGN_IDENTITY        Developer ID Application identity (falls back to ad-hoc "-" signing)
  AGENTSCREEN_ENTITLEMENTS         Optional entitlements plist path for Developer ID signing
  APPLE_NOTARY_KEY_PATH            Optional App Store Connect API .p8 key path for notarization
  APPLE_NOTARY_KEY_ID              App Store Connect API Key ID
  APPLE_NOTARY_ISSUER              App Store Connect API Issuer UUID
  APPLE_ID / APPLE_TEAM_ID / APPLE_APP_PASSWORD
                                   Alternative Apple ID notarization credentials
EOF
}

output_arg=""
version_override="${AGENTSCREEN_VERSION:-}"
build_override="${AGENTSCREEN_BUILD_NUMBER:-}"
native_only="${AGENTSCREEN_NATIVE_ONLY:-0}"
build_dmg="${AGENTSCREEN_BUILD_DMG:-0}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      [[ $# -ge 2 ]] || { echo "Missing value for --version" >&2; exit 2; }
      version_override="$2"
      shift 2
      ;;
    --build-number)
      [[ $# -ge 2 ]] || { echo "Missing value for --build-number" >&2; exit 2; }
      build_override="$2"
      shift 2
      ;;
    --native-only)
      native_only=1
      shift
      ;;
    --dmg)
      build_dmg=1
      shift
      ;;
    --no-dmg)
      build_dmg=0
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      echo "Unknown option: $1" >&2
      usage
      exit 2
      ;;
    *)
      if [[ -n "$output_arg" ]]; then
        echo "Unexpected positional argument: $1" >&2
        usage
        exit 2
      fi
      output_arg="$1"
      shift
      ;;
  esac
done

if [[ -z "$output_arg" ]]; then
  usage
  exit 2
fi

mkdir -p "$output_arg"
output=$(cd "$output_arg" && pwd)
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

scratch="$root/.build"
mkdir -p "$scratch"/{cache,config,security,module-cache}
export SWIFTPM_MODULECACHE_OVERRIDE="$scratch/module-cache"
export CLANG_MODULE_CACHE_PATH="$scratch/module-cache"
flags=(--cache-path "$scratch/cache" --config-path "$scratch/config" --security-path "$scratch/security" --manifest-cache local)
if [[ ${AGENTSCREEN_SWIFTPM_IN_MANAGED_SHELL:-0} == 1 ]]; then
  flags+=(--disable-sandbox)
fi

if [[ ${AGENTSCREEN_SKIP_TESTS:-0} != 1 ]]; then
  echo "==> Running Swift Testing suite" >&2
  test_flags=(--enable-swift-testing --disable-xctest)
  dev_dir=$(xcode-select -p 2>/dev/null || true)
  if [[ "$dev_dir" == "/Library/Developer/CommandLineTools" ]]; then
    clt_fw="$dev_dir/Library/Developer/Frameworks"
    test_flags+=(
      -Xswiftc -F -Xswiftc "$clt_fw"
      -Xswiftc -Xfrontend -Xswiftc -disable-cross-import-overlays
      -Xlinker -F -Xlinker "$clt_fw"
      -Xlinker -rpath -Xlinker "$clt_fw"
    )
  fi
  AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0 swift test "${flags[@]}" "${test_flags[@]}"
fi

arches=(arm64 x86_64)
if [[ "$native_only" == "1" ]]; then
  arches=("$(uname -m)")
fi

# Resolve version: explicit > exact git tag > brand/Info.plist
version="$version_override"
if [[ -z "$version" ]]; then
  if git_tag=$(git describe --tags --exact-match 2>/dev/null || true); then
    if [[ "$git_tag" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+ ]]; then
      version="$git_tag"
    fi
  fi
fi
version="${version#v}"
if [[ -z "$version" ]]; then
  version=$(/usr/libexec/PlistBuddy -c 'Print CFBundleShortVersionString' "$root/brand/Info.plist")
fi

# Resolve build number: explicit > GITHUB_RUN_NUMBER > brand/Info.plist
build_number="$build_override"
if [[ -z "$build_number" ]]; then
  if [[ -n "${GITHUB_RUN_NUMBER:-}" ]]; then
    build_number="$GITHUB_RUN_NUMBER"
  else
    build_number=$(/usr/libexec/PlistBuddy -c 'Print CFBundleVersion' "$root/brand/Info.plist")
  fi
fi

stage=$(mktemp -d "${TMPDIR:-/tmp}/agentscreen-pack.XXXXXX")
trap 'rm -rf "$stage"' EXIT
app="$stage/AgentScreen.app"
mkdir -p "$app/Contents/"{MacOS,Resources}

binaries=()
bundles_copied=0
for arch in "${arches[@]}"; do
  echo "==> Building AgentScreen ($arch-apple-macosx14.0, release)" >&2
  swift build -c release --product agentscreen "${flags[@]}" --triple "$arch-apple-macosx14.0" -Xswiftc -gnone
  bin=$(swift build -c release --product agentscreen "${flags[@]}" --triple "$arch-apple-macosx14.0" --show-bin-path)
  binaries+=("$bin/agentscreen")
  if [[ "$bundles_copied" -eq 0 ]]; then
    shopt -s nullglob
    for bundle in "$bin"/*.bundle; do
      bundle_name=$(basename "$bundle")
      ditto "$bundle" "$app/Contents/Resources/$bundle_name"
      bundles_copied=$((bundles_copied + 1))
    done
    shopt -u nullglob
  fi
done

if [[ "$bundles_copied" -eq 0 ]]; then
  echo "Error: no SwiftPM resource *.bundle found in build output" >&2
  exit 1
fi

lipo -create "${binaries[@]}" -output "$app/Contents/MacOS/agentscreen"
chmod 755 "$app/Contents/MacOS/agentscreen"

# Verify expected architectures and system-only dynamic library linkage (fat-binary safe).
actual_arches=$(lipo -archs "$app/Contents/MacOS/agentscreen")
echo "==> Binary architectures: $actual_arches" >&2
for arch in "${arches[@]}"; do
  if [[ " $actual_arches " != *" $arch "* ]]; then
    echo "Error: expected architecture $arch missing from binary ($actual_arches)" >&2
    exit 1
  fi
done

non_system_dylibs=$(otool -L "$app/Contents/MacOS/agentscreen" | awk '/^\t/ {print $1}' | grep -Ev '^(/System/Library/|/usr/lib/|@rpath/|@executable_path/)' || true)
if [[ -n "$non_system_dylibs" ]]; then
  echo "Error: binary links non-system dynamic libraries:" >&2
  printf '%s\n' "$non_system_dylibs" >&2
  exit 1
fi

echo "==> Rendering app icon" >&2
swift -module-cache-path "$scratch/module-cache" "$root/brand/render-icon.swift" "$stage/icon.png"
for pixels in 16 32 64 128 256 512 1024; do
  sips -z "$pixels" "$pixels" "$stage/icon.png" --out "$stage/icon-$pixels.png" >/dev/null
done
python3 "$root/brand/build-icns.py" "$stage" "$app/Contents/Resources/AgentScreen.icns"

cp "$root/brand/Info.plist" "$app/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $version" "$app/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleVersion $build_number" "$app/Contents/Info.plist"
plutil -lint "$app/Contents/Info.plist" >/dev/null

sign_target() {
  local target="$1"
  if [[ -n "${AGENTSCREEN_SIGN_IDENTITY:-}" ]]; then
    local sign_args=(--force --sign "$AGENTSCREEN_SIGN_IDENTITY" --options runtime --timestamp)
    if [[ -n "${AGENTSCREEN_ENTITLEMENTS:-}" ]]; then
      sign_args+=(--entitlements "$AGENTSCREEN_ENTITLEMENTS")
    fi
    codesign "${sign_args[@]}" "$target"
  else
    codesign --force --sign - "$target"
  fi
}

notary_ready() {
  [[ -n "${AGENTSCREEN_SIGN_IDENTITY:-}" ]] || return 1
  if [[ -n "${APPLE_NOTARY_KEY_PATH:-}" && -n "${APPLE_NOTARY_KEY_ID:-}" && -n "${APPLE_NOTARY_ISSUER:-}" ]]; then
    return 0
  fi
  if [[ -n "${APPLE_ID:-}" && -n "${APPLE_TEAM_ID:-}" && -n "${APPLE_APP_PASSWORD:-}" ]]; then
    return 0
  fi
  return 1
}

submit_notary() {
  local artifact="$1"
  echo "==> Submitting $(basename "$artifact") for Apple notarization" >&2
  if [[ -n "${APPLE_NOTARY_KEY_PATH:-}" && -n "${APPLE_NOTARY_KEY_ID:-}" && -n "${APPLE_NOTARY_ISSUER:-}" ]]; then
    xcrun notarytool submit "$artifact" \
      --key "$APPLE_NOTARY_KEY_PATH" \
      --key-id "$APPLE_NOTARY_KEY_ID" \
      --issuer "$APPLE_NOTARY_ISSUER" \
      --wait
  else
    xcrun notarytool submit "$artifact" \
      --apple-id "$APPLE_ID" \
      --team-id "$APPLE_TEAM_ID" \
      --password "$APPLE_APP_PASSWORD" \
      --wait
  fi
}

echo "==> Signing AgentScreen.app (version $version build $build_number)" >&2
sign_target "$app/Contents/MacOS/agentscreen"
sign_target "$app"
codesign --verify --strict --deep --verbose=2 "$app" >&2

if notary_ready; then
  notary_zip="$stage/AgentScreen-notarize.zip"
  ditto -c -k --keepParent "$app" "$notary_zip"
  submit_notary "$notary_zip"
  xcrun stapler staple "$app"
  xcrun stapler validate "$app"
  rm -f "$notary_zip"
else
  echo "==> Skipping notarization (Developer ID / notary credentials not configured; ad-hoc fallback)" >&2
fi

label=universal
if [[ ${#arches[@]} == 1 ]]; then
  label="${arches[0]}"
fi

# Package .zip archive (contains AgentScreen.app, CLI wrapper, README.md, and LICENSE)
mkdir -p "$stage/AgentScreen"
ditto "$app" "$stage/AgentScreen/AgentScreen.app"
cp "$root/scripts/agentscreen" "$stage/AgentScreen/agentscreen"
chmod 755 "$stage/AgentScreen/agentscreen"
cp "$root/README.md" "$stage/AgentScreen/README.md"
if [[ -f "$root/LICENSE" ]]; then
  cp "$root/LICENSE" "$stage/AgentScreen/LICENSE"
fi

zip_name="AgentScreen-$version-macOS-$label.zip"
ditto -c -k --keepParent "$stage/AgentScreen" "$stage/$zip_name"
mv "$stage/$zip_name" "$output/$zip_name"
(cd "$output" && shasum -a 256 "$zip_name" > "$zip_name.sha256" && shasum -a 256 -c "$zip_name.sha256" >&2)
printf '%s\n' "$output/$zip_name"

# Optional .dmg installer image
if [[ "$build_dmg" == "1" ]]; then
  dmg_stage="$stage/dmg-root"
  mkdir -p "$dmg_stage"
  ditto "$app" "$dmg_stage/AgentScreen.app"
  ln -s /Applications "$dmg_stage/Applications"
  cp "$root/scripts/agentscreen" "$dmg_stage/agentscreen"
  chmod 755 "$dmg_stage/agentscreen"
  cp "$root/README.md" "$dmg_stage/README.md"
  if [[ -f "$root/LICENSE" ]]; then
    cp "$root/LICENSE" "$dmg_stage/LICENSE"
  fi

  dmg_name="AgentScreen-$version-macOS-$label.dmg"
  dmg_tmp="$stage/$dmg_name"
  echo "==> Creating $dmg_name" >&2
  hdiutil create \
    -volname "AgentScreen $version" \
    -srcfolder "$dmg_stage" \
    -ov \
    -format UDZO \
    -imagekey zlib-level=9 \
    "$dmg_tmp" >/dev/null

  if [[ -n "${AGENTSCREEN_SIGN_IDENTITY:-}" ]]; then
    codesign --force --sign "$AGENTSCREEN_SIGN_IDENTITY" --timestamp "$dmg_tmp"
  fi
  if notary_ready; then
    submit_notary "$dmg_tmp"
    xcrun stapler staple "$dmg_tmp"
    xcrun stapler validate "$dmg_tmp"
  fi

  mv "$dmg_tmp" "$output/$dmg_name"
  (cd "$output" && shasum -a 256 "$dmg_name" > "$dmg_name.sha256" && shasum -a 256 -c "$dmg_name.sha256" >&2)
  printf '%s\n' "$output/$dmg_name"
fi
