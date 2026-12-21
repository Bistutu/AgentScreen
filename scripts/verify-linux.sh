#!/bin/sh
set -eu

binary=${1:-agentscreen}
output=${2:-/tmp/agentscreen-linux-verification.png}
pngcheck_bin=${3:-}
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export QA_BINARY="$binary" QA_OUTPUT="$output" QA_TEMP="$tmp"

if [ -z "$pngcheck_bin" ]; then
  if [ -x "$PWD/qa/pngcheck" ]; then
    pngcheck_bin="$PWD/qa/pngcheck"
  elif [ -d "$script_dir/../platforms/cmd/pngcheck" ] && command -v go >/dev/null 2>&1; then
    (cd "$script_dir/../platforms" && go build -o "$tmp/pngcheck" ./cmd/pngcheck)
    pngcheck_bin="$tmp/pngcheck"
  else
    echo "pngcheck binary not found; pass path as 3rd argument or install Go" >&2
    exit 1
  fi
fi

verify_png() {
  "$pngcheck_bin" "$1" "$2" "#268E68"
}

doctor_json=$("$binary" doctor --json)
printf '%s\n' "$doctor_json"
python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert d["ok"] and d["virtualDesktopAvailable"] and d["screenshotAvailable"], d' "$doctor_json"
"$binary" --version

if "$binary" screenshot --output "$tmp/outside.png"; then
  echo 'Capture outside a lease must fail' >&2
  exit 1
fi

lease_file="$tmp/lease.json"
"$binary" run --size 1280x720 --ttl 25 --lease-file "$lease_file" -- sh -eu -c '
  test "$(stat -c %a "$XAUTHORITY")" = 600
  test "$XDG_SESSION_TYPE" = x11
  test -z "${WAYLAND_DISPLAY+x}"
  printf "%s\n" "$DISPLAY" > "$QA_TEMP/display"
  printf "%s\n" "$XAUTHORITY" > "$QA_TEMP/authority"
  if command -v xdpyinfo >/dev/null 2>&1; then
    xdpyinfo | grep -E "dimensions: +1280x720 pixels"
    if XAUTHORITY=/dev/null xdpyinfo >/dev/null 2>&1; then
      echo "An unauthenticated X11 client connected" >&2
      exit 1
    fi
  fi
  if command -v xsetroot >/dev/null 2>&1; then
    xsetroot -solid "#268e68"
  fi
  "$QA_BINARY" screenshot --output "$QA_OUTPUT"
'
python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); assert d["backend"]=="xvfb" and d["size"]=={"width":1280,"height":720} and d["display"].startswith(":"), d' "$lease_file"
if command -v xsetroot >/dev/null 2>&1; then
  verify_png "$output" 1280x720
fi
test ! -e "$(cat "$tmp/authority")"
if command -v xdpyinfo >/dev/null 2>&1 && DISPLAY=$(cat "$tmp/display") XAUTHORITY=$(cat "$tmp/authority") xdpyinfo >/dev/null 2>&1; then
  echo 'Leased X server survived the command' >&2
  exit 1
fi

if command -v xsetroot >/dev/null 2>&1; then
  for size in 1920x1080 2560x1440 1080x1920 3840x2160; do
    label=$size
    if [ "$size" = 3840x2160 ]; then label=4k; fi
    image="${output%.png}-$label.png"
    QA_SIZE="$size" QA_PRESET_OUTPUT="$image" "$binary" run --size "$size" --ttl 45 -- sh -eu -c '
      if command -v xdpyinfo >/dev/null 2>&1; then
        xdpyinfo | grep -E "dimensions: +$QA_SIZE pixels"
      fi
      xsetroot -solid "#268e68"
      "$QA_BINARY" screenshot --output "$QA_PRESET_OUTPUT"
    '
    verify_png "$image" "$size"
  done
fi

for index in one two; do
  QA_SLOT="$index" "$binary" run --size 1280x720 --ttl 10 -- sh -eu -c '
    printf "%s\n" "$DISPLAY" > "$QA_TEMP/$QA_SLOT"
    for attempt in 1 2 3 4 5; do
      if [ -s "$QA_TEMP/one" ] && [ -s "$QA_TEMP/two" ]; then exit 0; fi
      sleep 1
    done
    exit 1
  ' &
  if [ "$index" = one ]; then first=$!; else second=$!; fi
done
wait "$first"
wait "$second"
test "$(cat "$tmp/one")" != "$(cat "$tmp/two")"

set +e
"$binary" run --size 1280x720 -- sh -c 'exit 23'
command_status=$?
"$binary" run --size 1280x720 --ttl 1 -- sh -c 'sleep 30'
expiry_status=$?
"$binary" run --size 1280x720 -- /nonexistent/agentscreen-binary
missing_status=$?
set -e
test "$command_status" -eq 23
test "$expiry_status" -eq 124
test "$missing_status" -ne 0
printf '%s\n' 'Linux Xvfb regression passed: pure-Go MIT-SHM PNG pixels, clean --lease-file JSON, WAYLAND_DISPLAY unset, private X11 auth, concurrent displays, cleanup, TTL, exit codes'
