// A minimal ustar writer for uploads into a container (flotila cp from
// the browser): regular files only, names up to 100 bytes.

const te = new TextEncoder()

function field(buf, off, len, s) {
  buf.set(te.encode(s).subarray(0, len), off)
}

function octal(n, len) {
  return n.toString(8).padStart(len - 1, '0') + '\0'
}

// tarFiles: [{ name, data: Uint8Array, mode?, mtime? (seconds) }] -> Blob.
export function tarFiles(files) {
  const parts = []
  for (const f of files) {
    const name = te.encode(f.name)
    if (!name.length || name.length > 100) throw new Error(`${f.name}: a name of 1-100 bytes`)
    const h = new Uint8Array(512)
    h.set(name, 0)
    field(h, 100, 8, octal(f.mode ?? 0o644, 8))
    field(h, 108, 8, octal(0, 8))
    field(h, 116, 8, octal(0, 8))
    field(h, 124, 12, octal(f.data.length, 12))
    field(h, 136, 12, octal(Math.floor(f.mtime ?? Date.now() / 1000), 12))
    field(h, 148, 8, '        ')
    h[156] = 0x30 // '0': a regular file
    field(h, 257, 6, 'ustar\0')
    field(h, 263, 2, '00')
    let sum = 0
    for (const b of h) sum += b
    field(h, 148, 8, sum.toString(8).padStart(6, '0') + '\0 ')
    parts.push(h, f.data)
    const pad = (512 - (f.data.length % 512)) % 512
    if (pad) parts.push(new Uint8Array(pad))
  }
  parts.push(new Uint8Array(1024))
  return new Blob(parts, { type: 'application/x-tar' })
}
