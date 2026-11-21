#!/bin/sh
set -eu

binary=${1:-sideframe}
output=${2:-/tmp/sideframe-linux-verification.png}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export QA_BINARY="$binary" QA_OUTPUT="$output" QA_TEMP="$tmp"

verify_png() {
  test "$(identify -format '%wx%h' "$1")" = "$2"
  convert "$1" -gravity center -crop 1x1+0+0 +repage -alpha off -colorspace sRGB -depth 8 txt:- |
    grep -qi '#268E68'
}

"$binary" doctor --json
if "$binary" screenshot --output "$tmp/outside.png"; then
  echo 'Capture outside a lease must fail' >&2
  exit 1
fi
"$binary" run --size 1280x720 --ttl 25 --json -- sh -eu -c '
  test "$(stat -c %a "$XAUTHORITY")" = 600
  test "$XDG_SESSION_TYPE" = x11
  printf "%s\n" "$DISPLAY" > "$QA_TEMP/display"
  printf "%s\n" "$XAUTHORITY" > "$QA_TEMP/authority"
  xdpyinfo | grep -E "dimensions: +1280x720 pixels"
  if XAUTHORITY=/dev/null xdpyinfo >/dev/null 2>&1; then
    echo "An unauthenticated X11 client connected" >&2
    exit 1
  fi
  xsetroot -solid "#268e68"
  "$QA_BINARY" screenshot --output "$QA_OUTPUT"
'
verify_png "$output" 1280x720
test ! -e "$(cat "$tmp/authority")"
if DISPLAY=$(cat "$tmp/display") XAUTHORITY=$(cat "$tmp/authority") xdpyinfo >/dev/null 2>&1; then
  echo 'Leased X server survived the command' >&2
  exit 1
fi

for size in 1920x1080 2560x1440 1080x1920 3840x2160; do
  label=$size
  if [ "$size" = 3840x2160 ]; then label=4k; fi
  image="${output%.png}-$label.png"
  QA_SIZE="$size" QA_PRESET_OUTPUT="$image" "$binary" run --size "$size" --ttl 45 -- sh -eu -c '
    xdpyinfo | grep -E "dimensions: +$QA_SIZE pixels"
    xsetroot -solid "#268e68"
    "$QA_BINARY" screenshot --output "$QA_PRESET_OUTPUT"
  '
  verify_png "$image" "$size"
done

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
set -e
test "$command_status" -eq 23
test "$expiry_status" -eq 124
printf '%s\n' 'Linux Xvfb regression passed: 720p, 1080p, 1440p, portrait and 4K, PNG pixels, private X11 auth, cleanup, TTL, exit code'
