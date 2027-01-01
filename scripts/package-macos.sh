#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
Usage: scripts/package-macos.sh <output-directory> [options]

Options:
  --version <semver>       Override CFBundleShortVersionString (default: exact git tag or mygo.json)
  --build-number <number>  Override CFBundleVersion (default: GITHUB_RUN_NUMBER or 1)
  --native-only            Build only for the current host architecture instead of universal arm64+amd64
  --dmg                    Also create a compressed macOS .dmg installer image
  --no-dmg                 Skip .dmg creation (default unless AGENTSCREEN_BUILD_DMG=1)
  --skip-frontend          Skip building frontend/dist before packaging
  --skip-tests             Skip running Go/frontend tests before packaging
  -h, --help               Show this help text

Environment variables:
  AGENTSCREEN_VERSION              Same as --version
  AGENTSCREEN_BUILD_NUMBER         Same as --build-number
  AGENTSCREEN_NATIVE_ONLY=1        Same as --native-only
  AGENTSCREEN_BUILD_DMG=1          Same as --dmg
  AGENTSCREEN_SKIP_FRONTEND=1      Same as --skip-frontend
  AGENTSCREEN_SKIP_TESTS=1         Same as --skip-tests
  AGENTSCREEN_SIGN_IDENTITY        Developer ID Application identity (falls back to ad-hoc "-" signing)
  AGENTSCREEN_ENTITLEMENTS         Entitlements plist path (default: assets/entitlements.plist)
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
skip_frontend="${AGENTSCREEN_SKIP_FRONTEND:-0}"
skip_tests="${AGENTSCREEN_SKIP_TESTS:-0}"

require_arg() {
  if [[ "$1" -lt 2 ]]; then
    echo "ERROR: Missing value for option $2" >&2
    exit 2
  fi
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      require_arg $# "$1"
      version_override="$2"
      shift 2
      ;;
    --build-number)
      require_arg $# "$1"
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
    --skip-frontend)
      skip_frontend=1
      shift
      ;;
    --skip-tests)
      skip_tests=1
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

stage=""
cleanup_temp() {
  if [[ -n "$stage" ]]; then
    rm -rf "$stage"
  fi
}
trap cleanup_temp EXIT

# Resolve version: explicit > exact git tag > mygo.json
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
  version=$(node -p 'JSON.parse(require("fs").readFileSync("mygo.json","utf8")).version')
fi

# Resolve build number: explicit > GITHUB_RUN_NUMBER > 1
build_number="$build_override"
if [[ -z "$build_number" ]]; then
  build_number="${GITHUB_RUN_NUMBER:-1}"
fi

commit=$(git rev-parse --short HEAD 2>/dev/null || echo dev)
build_date=$(date -u +%Y-%m-%dT%H:%M:%SZ)
ldflags="-s -w -X github.com/Bistutu/AgentScreen/internal/buildinfo.Version=${version} -X github.com/Bistutu/AgentScreen/internal/buildinfo.Commit=${commit} -X github.com/Bistutu/AgentScreen/internal/buildinfo.BuildDate=${build_date}"
sign_identity="${AGENTSCREEN_SIGN_IDENTITY:--}"
entitlements_path="${AGENTSCREEN_ENTITLEMENTS:-$root/assets/entitlements.plist}"

if [[ "$skip_frontend" -eq 0 ]]; then
  echo "==> Building frontend/dist" >&2
  npm --prefix frontend run build
fi

if [[ "$skip_tests" -eq 0 ]]; then
  echo "==> Running hardware-safe Go & frontend test suites" >&2
  CGO_ENABLED=0 go vet ./...
  AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0 CGO_ENABLED=1 go test -race -count=1 ./...
  npm --prefix frontend run test:unit
fi

host_arch=$(uname -m)
if [[ "$host_arch" == "x86_64" ]]; then
  host_goarch="amd64"
else
  host_goarch="$host_arch"
fi

go_arches=(arm64 amd64)
if [[ "$native_only" -eq 1 ]]; then
  go_arches=("$host_goarch")
fi

stage=$(mktemp -d "${TMPDIR:-/tmp}/agentscreen-pack.XXXXXX")
app="$stage/AgentScreen.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
binaries=()

for arch in "${go_arches[@]}"; do
  echo "==> Building AgentScreen v${version} (darwin/${arch}, commit ${commit})" >&2
  built_bin="$stage/AgentScreen-darwin-${arch}"
  CGO_ENABLED=0 GOOS=darwin GOARCH="${arch}" go build -trimpath -ldflags "${ldflags}" -o "${built_bin}" .
  chmod 755 "${built_bin}"
  binaries+=("$built_bin")
done

final_bin="$app/Contents/MacOS/AgentScreen"
if [[ "${#binaries[@]}" -gt 1 ]]; then
  echo "==> Creating universal binary via lipo" >&2
  lipo -create "${binaries[@]}" -output "$final_bin"
else
  cp "${binaries[0]}" "$final_bin"
fi
chmod 755 "$final_bin"

# Verify expected Mach-O architectures and system-only dynamic library linkage across all slices
actual_arches=$(lipo -archs "$final_bin")
echo "==> Binary architectures: $actual_arches" >&2
for arch in "${go_arches[@]}"; do
  expected_macho="$arch"
  if [[ "$arch" == "amd64" ]]; then
    expected_macho="x86_64"
  fi
  if [[ " $actual_arches " != *" $expected_macho "* ]]; then
    echo "Error: expected architecture $expected_macho missing from binary ($actual_arches)" >&2
    exit 1
  fi
done

non_system_dylibs=$(otool -arch all -L "$final_bin" | awk '/^\t/ {print $1}' | sort -u | grep -Ev '^(/System/Library/|/usr/lib/|@rpath/|@executable_path/)' || true)
if [[ -n "$non_system_dylibs" ]]; then
  echo "Error: binary links non-system dynamic libraries:" >&2
  printf '%s\n' "$non_system_dylibs" >&2
  exit 1
fi

# Ensure single canonical icon (no duplicate AppIcon.icns) and complete Info.plist/PkgInfo
rm -f "$app/Contents/Resources/AppIcon.icns"
if [[ -f "$root/assets/AgentScreen.icns" ]]; then
  cp "$root/assets/AgentScreen.icns" "$app/Contents/Resources/AgentScreen.icns"
fi
printf 'APPL????' > "$app/Contents/PkgInfo"

plist_path="$app/Contents/Info.plist"
cat > "$plist_path" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDisplayName</key>
	<string>AgentScreen</string>
	<key>CFBundleExecutable</key>
	<string>AgentScreen</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>AgentScreen</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>LSApplicationCategoryType</key>
	<string>public.app-category.developer-tools</string>
	<key>LSUIElement</key>
	<false/>
	<key>NSPrincipalClass</key>
	<string>NSApplication</string>
</dict>
</plist>
PLIST
set_plist() {
  local key="$1" type="$2" val="$3"
  /usr/libexec/PlistBuddy -c "Set :${key} ${val}" "$plist_path" 2>/dev/null || \
    /usr/libexec/PlistBuddy -c "Add :${key} ${type} ${val}" "$plist_path"
}

set_plist CFBundleIdentifier string "dev.agentscreen.app"
set_plist CFBundleShortVersionString string "$version"
set_plist CFBundleVersion string "$build_number"
set_plist CFBundleIconFile string "AgentScreen"
set_plist LSMinimumSystemVersion string "14.0"
set_plist NSHighResolutionCapable bool true
set_plist NSSupportsAutomaticGraphicsSwitching bool true
set_plist NSScreenCaptureUsageDescription string "AgentScreen captures virtual displays to provide live previews and screenshots to local developer tools."
set_plist NSAccessibilityUsageDescription string "AgentScreen uses Accessibility to move application windows onto virtual displays when requested."

/usr/libexec/PlistBuddy -c "Delete :CFBundleLocalizations" "$plist_path" 2>/dev/null || true
/usr/libexec/PlistBuddy -c "Add :CFBundleLocalizations array" "$plist_path"
/usr/libexec/PlistBuddy -c "Add :CFBundleLocalizations:0 string en" "$plist_path"
/usr/libexec/PlistBuddy -c "Add :CFBundleLocalizations:1 string zh-Hans" "$plist_path"
plutil -lint "$plist_path" >/dev/null

# Inside-out code signing (avoid deprecated --deep; attach entitlements for Developer ID)
sign_target() {
  local target="$1"
  if [[ "$sign_identity" == "-" ]]; then
    codesign --force --sign - "$target"
  else
    local sign_args=(--force --sign "$sign_identity" --options runtime --timestamp)
    if [[ -f "$entitlements_path" ]]; then
      sign_args+=(--entitlements "$entitlements_path")
    fi
    codesign "${sign_args[@]}" "$target"
  fi
}

notary_ready() {
  [[ "$sign_identity" != "-" ]] || return 1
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

echo "==> Signing AgentScreen.app (v${version}, build ${build_number}, identity=${sign_identity})" >&2
sign_target "$final_bin"
sign_target "$app"
codesign --verify --strict --verbose=2 "$app" >&2

if notary_ready; then
  notary_zip="$stage/AgentScreen-notarize.zip"
  ditto -c -k --sequesterRsrc --keepParent "$app" "$notary_zip"
  submit_notary "$notary_zip"
  xcrun stapler staple "$app"
  xcrun stapler validate "$app"
  rm -f "$notary_zip"
else
  echo "==> Skipping notarization (Developer ID / notary credentials not configured; ad-hoc fallback)" >&2
fi

label=universal
if [[ "${#go_arches[@]}" -eq 1 ]]; then
  if [[ "${go_arches[0]}" == "amd64" ]]; then
    label="x86_64"
  else
    label="${go_arches[0]}"
  fi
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

zip_name="AgentScreen-${version}-macOS-${label}.zip"
ditto -c -k --sequesterRsrc --keepParent "$stage/AgentScreen" "$stage/$zip_name"
mv "$stage/$zip_name" "$output/$zip_name"
(cd "$output" && shasum -a 256 "$zip_name" > "$zip_name.sha256" && shasum -a 256 -c "$zip_name.sha256" >&2)
printf '%s\n' "$output/$zip_name"

# Optional .dmg installer image with /Applications symlink & retry on busy hdiutil
if [[ "$build_dmg" -eq 1 ]]; then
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

  dmg_name="AgentScreen-${version}-macOS-${label}.dmg"
  dmg_tmp="$stage/$dmg_name"
  echo "==> Creating $dmg_name" >&2
  dmg_ok=0
  dmg_err=""
  for attempt in 1 2 3; do
    if dmg_err=$(hdiutil create -volname "AgentScreen $version" -fs APFS -srcfolder "$dmg_stage" -ov -format UDZO -imagekey zlib-level=9 "$dmg_tmp" 2>&1); then
      dmg_ok=1
      break
    fi
    rm -f "$dmg_tmp"
    sleep 2
  done

  if [[ "$dmg_ok" -ne 1 ]]; then
    echo "Error: hdiutil failed to create $dmg_name: $dmg_err" >&2
    exit 1
  fi

  if [[ "$sign_identity" != "-" ]]; then
    codesign --force --sign "$sign_identity" --timestamp "$dmg_tmp"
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
