export const ASPF_VERSION = 1;
export const ASPF_HEADER_BYTES = 16;
export const ASPF_TILE_HEADER_BYTES = 8;
export const ASPF_FLAG_KEYFRAME = 1;

const ASPF_MAGIC_0 = 0x41; // 'A'
const ASPF_MAGIC_1 = 0x53; // 'S'
const ASPF_MAGIC_2 = 0x50; // 'P'
const ASPF_MAGIC_3 = 0x46; // 'F'

export interface AspfTile {
  x: number;
  y: number;
  w: number;
  h: number;
  data: Uint8ClampedArray<ArrayBuffer>;
}

export interface AspfFrame {
  version: number;
  flags: number;
  isKeyframe: boolean;
  tileCount: number;
  width: number;
  height: number;
  seq32: number;
  tiles: AspfTile[];
}

/**
 * Parses an ASPF v1 binary dirty-tile packet using zero-copy Uint8ClampedArray
 * views directly over the provided ArrayBuffer.
 *
 * Wire format (little-endian):
 *   [0..3]   "ASPF"
 *   [4]      version (1)
 *   [5]      flags (bit 0 = keyframe)
 *   [6..7]   tileCount (uint16)
 *   [8..9]   frameWidth (uint16)
 *   [10..11] frameHeight (uint16)
 *   [12..15] seq32 (uint32)
 *   Per tile:
 *     x, y, w, h (4 x uint16 LE)
 *     w * h * 4 tight RGBA bytes
 */
export function parseAspfFrame(buffer: ArrayBuffer): AspfFrame {
  const totalLen = buffer.byteLength;
  if (totalLen < ASPF_HEADER_BYTES) {
    throw new RangeError(`ASPF packet too short: ${totalLen} bytes (min ${ASPF_HEADER_BYTES})`);
  }

  const view = new DataView(buffer);
  if (
    view.getUint8(0) !== ASPF_MAGIC_0 ||
    view.getUint8(1) !== ASPF_MAGIC_1 ||
    view.getUint8(2) !== ASPF_MAGIC_2 ||
    view.getUint8(3) !== ASPF_MAGIC_3
  ) {
    throw new RangeError("ASPF packet has invalid magic header");
  }

  const version = view.getUint8(4);
  if (version !== ASPF_VERSION) {
    throw new RangeError(`Unsupported ASPF version: ${version}`);
  }

  const flags = view.getUint8(5);
  const isKeyframe = (flags & ASPF_FLAG_KEYFRAME) !== 0;
  const tileCount = view.getUint16(6, true);
  const width = view.getUint16(8, true);
  const height = view.getUint16(10, true);
  const seq32 = view.getUint32(12, true);

  if (width === 0 || height === 0) {
    throw new RangeError(`ASPF frame has invalid dimensions: ${width}x${height}`);
  }

  let offset = ASPF_HEADER_BYTES;
  const tiles: AspfTile[] = new Array(tileCount);

  for (let i = 0; i < tileCount; i += 1) {
    if (offset + ASPF_TILE_HEADER_BYTES > totalLen) {
      throw new RangeError(`ASPF tile ${i} header truncated at offset ${offset}`);
    }
    const x = view.getUint16(offset, true);
    const y = view.getUint16(offset + 2, true);
    const w = view.getUint16(offset + 4, true);
    const h = view.getUint16(offset + 6, true);
    offset += ASPF_TILE_HEADER_BYTES;

    if (w === 0 || h === 0) {
      throw new RangeError(`ASPF tile ${i} has empty dimensions: ${w}x${h}`);
    }
    if (x + w > width || y + h > height) {
      throw new RangeError(
        `ASPF tile ${i} (${x},${y} ${w}x${h}) exceeds frame bounds ${width}x${height}`
      );
    }

    const pixelBytes = w * h * 4;
    if (offset + pixelBytes > totalLen) {
      throw new RangeError(
        `ASPF tile ${i} pixel payload truncated: need ${pixelBytes} bytes at offset ${offset}, total ${totalLen}`
      );
    }

    const data = new Uint8ClampedArray(buffer, offset, pixelBytes);
    offset += pixelBytes;
    tiles[i] = { x, y, w, h, data };
  }

  if (offset !== totalLen) {
    throw new RangeError(`ASPF packet has ${totalLen - offset} unexpected trailing bytes`);
  }

  return {
    version,
    flags,
    isKeyframe,
    tileCount,
    width,
    height,
    seq32,
    tiles,
  };
}

/**
 * Paints parsed ASPF tiles onto a 2D canvas context using putImageData.
 */
export function paintAspfFrame(ctx: CanvasRenderingContext2D, frame: AspfFrame): void {
  for (let i = 0; i < frame.tiles.length; i += 1) {
    const tile = frame.tiles[i];
    ctx.putImageData(new ImageData(tile.data, tile.w, tile.h), tile.x, tile.y);
  }
}

/**
 * Encodes tiles into an ASPF v1 packet buffer (used by unit tests and tooling).
 */
export function encodeAspfFrame(
  width: number,
  height: number,
  seq32: number,
  isKeyframe: boolean,
  tiles: readonly { x: number; y: number; w: number; h: number; data: Uint8Array | Uint8ClampedArray }[]
): ArrayBuffer {
  let totalBytes = ASPF_HEADER_BYTES;
  for (const tile of tiles) {
    totalBytes += ASPF_TILE_HEADER_BYTES + tile.w * tile.h * 4;
  }
  const buffer = new ArrayBuffer(totalBytes);
  const view = new DataView(buffer);
  const bytes = new Uint8Array(buffer);

  view.setUint8(0, ASPF_MAGIC_0);
  view.setUint8(1, ASPF_MAGIC_1);
  view.setUint8(2, ASPF_MAGIC_2);
  view.setUint8(3, ASPF_MAGIC_3);
  view.setUint8(4, ASPF_VERSION);
  view.setUint8(5, isKeyframe ? ASPF_FLAG_KEYFRAME : 0);
  view.setUint16(6, tiles.length, true);
  view.setUint16(8, width, true);
  view.setUint16(10, height, true);
  view.setUint32(12, seq32 >>> 0, true);

  let offset = ASPF_HEADER_BYTES;
  for (const tile of tiles) {
    const expected = tile.w * tile.h * 4;
    if (tile.data.byteLength !== expected) {
      throw new RangeError(`Tile data length ${tile.data.byteLength} != expected ${expected}`);
    }
    view.setUint16(offset, tile.x, true);
    view.setUint16(offset + 2, tile.y, true);
    view.setUint16(offset + 4, tile.w, true);
    view.setUint16(offset + 6, tile.h, true);
    offset += ASPF_TILE_HEADER_BYTES;
    bytes.set(tile.data, offset);
    offset += expected;
  }
  return buffer;
}
