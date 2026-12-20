#!/bin/sh
set -eu

binary=${1:-agentscreen}
output=${2:-/tmp/agentscreen-linux-verification.png}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export QA_BINARY="$binary" QA_OUTPUT="$output" QA_TEMP="$tmp"

verify_png() {
  python3 - "$1" "$2" <<'PY'
import struct, sys, zlib
path, expected = sys.argv[1], sys.argv[2]
exp_w, exp_h = map(int, expected.split("x"))
data = open(path, "rb").read()
assert data[:8] == b"\x89PNG\r\n\x1a\n", "missing PNG signature"
pos = 8
ihdr = None
idat = bytearray()
while pos < len(data):
    length = struct.unpack(">I", data[pos:pos+4])[0]
    ctype = data[pos+4:pos+8]
    payload = data[pos+8:pos+8+length]
    pos += 12 + length
    if ctype == b"IHDR":
        ihdr = struct.unpack(">IIBBBBB", payload)
    elif ctype == b"IDAT":
        idat.extend(payload)
    elif ctype == b"IEND":
        break
assert ihdr is not None, "missing IHDR"
w, h, bit_depth, color_type, _, _, _ = ihdr
assert (w, h) == (exp_w, exp_h), f"got {w}x{h}, want {exp_w}x{exp_h}"
assert bit_depth == 8 and color_type in (2, 6), f"unexpected format: depth={bit_depth} type={color_type}"
bpp = 3 if color_type == 2 else 4
stride = w * bpp
raw = zlib.decompress(bytes(idat))
def paeth(a, b, c):
    p = a + b - c
    pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
    if pa <= pb and pa <= pc: return a
    return b if pb <= pc else c
prev = bytearray(stride)
center_y = h // 2
center_px = None
row_off = 0
for y in range(h):
    ftype = raw[row_off]
    row = bytearray(raw[row_off+1:row_off+1+stride])
    row_off += 1 + stride
    if ftype == 1:
        for i in range(bpp, stride): row[i] = (row[i] + row[i-bpp]) & 0xFF
    elif ftype == 2:
        for i in range(stride): row[i] = (row[i] + prev[i]) & 0xFF
    elif ftype == 3:
        for i in range(stride):
            a = row[i-bpp] if i >= bpp else 0
            row[i] = (row[i] + ((a + prev[i]) >> 1)) & 0xFF
    elif ftype == 4:
        for i in range(stride):
            a = row[i-bpp] if i >= bpp else 0
            b = prev[i]
            c = prev[i-bpp] if i >= bpp else 0
            row[i] = (row[i] + paeth(a, b, c)) & 0xFF
    if y == center_y:
        cx = (w // 2) * bpp
        center_px = tuple(row[cx:cx+3])
    prev = row
assert center_px == (0x26, 0x8E, 0x68), f"center pixel {center_px}, want (38, 142, 104)"
PY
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
