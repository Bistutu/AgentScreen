#!/bin/bash
set -euo pipefail

if [[ $# != 1 ]]; then
  echo 'Usage: scripts/package-macos.sh <output-directory>' >&2
  exit 2
fi
mkdir -p "$1"
output=$(cd "$1" && pwd)
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
scratch="$root/.build"
mkdir -p "$scratch"/{cache,config,security,module-cache}
export SWIFTPM_MODULECACHE_OVERRIDE="$scratch/module-cache"
export CLANG_MODULE_CACHE_PATH="$scratch/module-cache"
flags=(--cache-path "$scratch/cache" --config-path "$scratch/config" --security-path "$scratch/security" --manifest-cache local)
if [[ ${AGENTSCREEN_SWIFTPM_IN_MANAGED_SHELL:-0} == 1 ]]; then flags+=(--disable-sandbox); fi

if [[ ${AGENTSCREEN_SKIP_TESTS:-0} != 1 ]]; then
  swift test "${flags[@]}"
fi

arches=(arm64 x86_64)
if [[ ${AGENTSCREEN_NATIVE_ONLY:-0} == 1 ]]; then arches=("$(uname -m)"); fi

stage=$(mktemp -d "${TMPDIR:-/tmp}/agentscreen-pack.XXXXXX")
trap 'rm -rf "$stage"' EXIT
app="$stage/AgentScreen.app"
mkdir -p "$app/Contents/"{MacOS,Resources}
binaries=()
for arch in "${arches[@]}"; do
  swift build -c release "${flags[@]}" --triple "$arch-apple-macosx14.0" -Xswiftc -gnone
  bin=$(swift build -c release "${flags[@]}" --triple "$arch-apple-macosx14.0" --show-bin-path)
  binaries+=("$bin/agentscreen")
  if [[ ! -d "$app/Contents/Resources/AgentScreen_AgentScreen.bundle" ]]; then
    ditto "$bin/AgentScreen_AgentScreen.bundle" "$app/Contents/Resources/AgentScreen_AgentScreen.bundle"
  fi
done
lipo -create "${binaries[@]}" -output "$app/Contents/MacOS/agentscreen"
chmod 755 "$app/Contents/MacOS/agentscreen"

swift -module-cache-path "$scratch/module-cache" brand/render-icon.swift "$stage/icon.png"
for pixels in 16 32 64 128 256 512 1024; do
  sips -z "$pixels" "$pixels" "$stage/icon.png" --out "$stage/icon-$pixels.png" >/dev/null
done
python3 "$root/brand/build-icns.py" "$stage" "$app/Contents/Resources/AgentScreen.icns"
cp "$root/brand/Info.plist" "$app/Contents/Info.plist"
version=$(/usr/libexec/PlistBuddy -c 'Print CFBundleShortVersionString' "$app/Contents/Info.plist")
if [[ -n ${AGENTSCREEN_SIGN_IDENTITY:-} ]]; then
  codesign --force --sign "$AGENTSCREEN_SIGN_IDENTITY" --options runtime --timestamp "$app"
else
  codesign --force --sign - "$app"
fi
codesign --verify --strict --verbose=2 "$app"
lipo -archs "$app/Contents/MacOS/agentscreen"

mkdir "$stage/AgentScreen"
mv "$app" "$stage/AgentScreen/"
cp scripts/agentscreen "$stage/AgentScreen/"
cp README.md "$stage/AgentScreen/"
if [[ -f LICENSE ]]; then cp LICENSE "$stage/AgentScreen/"; fi
label=universal
if [[ ${#arches[@]} == 1 ]]; then label=${arches[0]}; fi
archive="AgentScreen-$version-macOS-$label.zip"
ditto -c -k --keepParent "$stage/AgentScreen" "$stage/$archive"
mv "$stage/$archive" "$output/$archive"
(cd "$output" && shasum -a 256 "$archive" > "$archive.sha256")
printf '%s\n' "$output/$archive"
