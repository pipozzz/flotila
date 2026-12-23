// PNG decode/encode and a pixel diff on node:zlib alone, for
// test/ui/visual.mjs. Decodes what Chrome's screenshots are (8-bit RGB or
// RGBA, gray too, not interlaced); encodes opaque RGB, unfiltered, with
// deflate at level 9, so baselines stay small.
import { deflateSync, inflateSync } from 'node:zlib'

const SIG = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])

const crcTable = (() => {
  const t = new Uint32Array(256)
  for (let n = 0; n < 256; n++) {
    let c = n
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1
    t[n] = c >>> 0
  }
  return t
})()
function crc32(buf) {
  let c = 0xffffffff
  for (let i = 0; i < buf.length; i++) c = crcTable[(c ^ buf[i]) & 255] ^ (c >>> 8)
  return (c ^ 0xffffffff) >>> 0
}

const paeth = (a, b, c) => {
  const p = a + b - c, pa = Math.abs(p - a), pb = Math.abs(p - b), pc = Math.abs(p - c)
  return pa <= pb && pa <= pc ? a : pb <= pc ? b : c
}

// decode: { width, height, data } with data RGBA, 4 bytes a pixel.
export function decode(buf) {
  if (!buf.subarray(0, 8).equals(SIG)) throw new Error('not a PNG')
  let off = 8, width = 0, height = 0, depth = 0, type = 0, interlace = 0
  const idat = []
  while (off < buf.length) {
    const len = buf.readUInt32BE(off), kind = buf.toString('latin1', off + 4, off + 8)
    const body = buf.subarray(off + 8, off + 8 + len)
    if (kind === 'IHDR') {
      width = body.readUInt32BE(0); height = body.readUInt32BE(4)
      depth = body[8]; type = body[9]; interlace = body[12]
    } else if (kind === 'IDAT') idat.push(body)
    else if (kind === 'IEND') break
    off += 12 + len
  }
  const channels = { 0: 1, 2: 3, 4: 2, 6: 4 }[type]
  if (depth !== 8 || !channels || interlace) throw new Error(`unsupported PNG: depth ${depth}, color type ${type}, interlace ${interlace}`)
  const raw = inflateSync(Buffer.concat(idat))
  const stride = width * channels
  if (raw.length < height * (stride + 1)) throw new Error('truncated PNG data')
  const px = Buffer.alloc(height * stride)
  for (let y = 0; y < height; y++) {
    const f = raw[y * (stride + 1)], src = y * (stride + 1) + 1, dst = y * stride, up = dst - stride
    for (let x = 0; x < stride; x++) {
      const a = x >= channels ? px[dst + x - channels] : 0
      const b = y ? px[up + x] : 0
      const c = y && x >= channels ? px[up + x - channels] : 0
      const v = raw[src + x]
      px[dst + x] = (f === 0 ? v : f === 1 ? v + a : f === 2 ? v + b : f === 3 ? v + ((a + b) >> 1) : v + paeth(a, b, c)) & 255
    }
  }
  if (channels === 4) return { width, height, data: px }
  const data = Buffer.alloc(width * height * 4)
  for (let i = 0, j = 0; i < width * height; i++, j += channels) {
    const [r, g, b, a] = channels === 3 ? [px[j], px[j + 1], px[j + 2], 255]
      : channels === 1 ? [px[j], px[j], px[j], 255] : [px[j], px[j], px[j], px[j + 1]]
    data[i * 4] = r; data[i * 4 + 1] = g; data[i * 4 + 2] = b; data[i * 4 + 3] = a
  }
  return { width, height, data }
}

function chunk(kind, body) {
  const head = Buffer.alloc(8)
  head.writeUInt32BE(body.length, 0); head.write(kind, 4, 'latin1')
  const crc = Buffer.alloc(4)
  crc.writeUInt32BE(crc32(Buffer.concat([head.subarray(4), body])))
  return Buffer.concat([head, body, crc])
}

// encode: an opaque RGB PNG of { width, height, data } (RGBA; alpha is
// dropped). Same pixels, same bytes.
export function encode({ width, height, data }) {
  const stride = width * 3
  const rgb = Buffer.alloc(height * stride)
  for (let i = 0; i < width * height; i++) {
    rgb[i * 3] = data[i * 4]; rgb[i * 3 + 1] = data[i * 4 + 1]; rgb[i * 3 + 2] = data[i * 4 + 2]
  }
  // No filter on any row: flat UI screenshots deflate about 15% smaller
  // unfiltered than with a per-row choice of Sub/Up/Paeth.
  const out = Buffer.alloc(height * (stride + 1))
  for (let y = 0; y < height; y++) rgb.copy(out, y * (stride + 1) + 1, y * stride, (y + 1) * stride)
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(width, 0); ihdr.writeUInt32BE(height, 4)
  ihdr[8] = 8; ihdr[9] = 2 // 8-bit RGB, deflate, filter set 0, no interlace
  return Buffer.concat([SIG, chunk('IHDR', ihdr), chunk('IDAT', deflateSync(out, { level: 9, memLevel: 9 })), chunk('IEND', Buffer.alloc(0))])
}

// diff: pixels where a channel differs by more than tolerance (0-255).
// image: the expected image faded, changed pixels red. Different sizes:
// every pixel counts as changed, the image is the larger box.
export function diff(expected, actual, tolerance = 0) {
  const width = Math.max(expected.width, actual.width), height = Math.max(expected.height, actual.height)
  const data = Buffer.alloc(width * height * 4)
  const same = expected.width === actual.width && expected.height === actual.height
  let changed = 0
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const o = (y * width + x) * 4
      const inE = x < expected.width && y < expected.height, inA = x < actual.width && y < actual.height
      const e = (y * expected.width + x) * 4, a = (y * actual.width + x) * 4
      let bad = !same || !inE || !inA
      if (!bad) {
        for (let c = 0; c < 4; c++) if (Math.abs(expected.data[e + c] - actual.data[a + c]) > tolerance) { bad = true; break }
      }
      if (bad) { changed++; data[o] = 230; data[o + 1] = 0; data[o + 2] = 40; data[o + 3] = 255; continue }
      const l = 0.299 * expected.data[e] + 0.587 * expected.data[e + 1] + 0.114 * expected.data[e + 2]
      const v = Math.round(255 - (255 - l) * 0.25)
      data[o] = v; data[o + 1] = v; data[o + 2] = v; data[o + 3] = 255
    }
  }
  return { changed, total: width * height, image: { width, height, data } }
}
