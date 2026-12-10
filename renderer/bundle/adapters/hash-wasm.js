// hash-wasm compiles WebAssembly, which the page's content security policy
// refuses. The pages use only its md5, given here in plain JavaScript with the
// same answer: a promise of the lowercase hex digest of the UTF-8 text.
const S = [7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22,
  5, 9, 14, 20, 5, 9, 14, 20, 5, 9, 14, 20, 5, 9, 14, 20,
  4, 11, 16, 23, 4, 11, 16, 23, 4, 11, 16, 23, 4, 11, 16, 23,
  6, 10, 15, 21, 6, 10, 15, 21, 6, 10, 15, 21, 6, 10, 15, 21]

const K = new Int32Array(64)
for (let i = 0; i < 64; i++) K[i] = Math.floor(Math.abs(Math.sin(i + 1)) * 0x100000000) | 0

function bytesOf(data) {
  if (data instanceof Uint8Array) return data
  if (data instanceof ArrayBuffer) return new Uint8Array(data)
  if (ArrayBuffer.isView(data)) return new Uint8Array(data.buffer, data.byteOffset, data.byteLength)
  return new TextEncoder().encode(String(data))
}

export function md5Hex(data) {
  const input = bytesOf(data)
  const n = input.length
  const total = (((n + 8) >>> 6) + 1) << 6
  const buf = new Uint8Array(total)
  buf.set(input)
  buf[n] = 0x80
  const view = new DataView(buf.buffer)
  view.setUint32(total - 8, (n << 3) >>> 0, true)
  view.setUint32(total - 4, Math.floor(n / 0x20000000), true)

  let a0 = 0x67452301, b0 = 0xefcdab89 | 0, c0 = 0x98badcfe | 0, d0 = 0x10325476
  const M = new Int32Array(16)
  for (let off = 0; off < total; off += 64) {
    for (let j = 0; j < 16; j++) M[j] = view.getInt32(off + j * 4, true)
    let a = a0, b = b0, c = c0, d = d0
    for (let i = 0; i < 64; i++) {
      let f, g
      if (i < 16) { f = (b & c) | (~b & d); g = i }
      else if (i < 32) { f = (d & b) | (~d & c); g = (5 * i + 1) & 15 }
      else if (i < 48) { f = b ^ c ^ d; g = (3 * i + 5) & 15 }
      else { f = c ^ (b | ~d); g = (7 * i) & 15 }
      const x = (a + f + K[i] + M[g]) | 0
      a = d
      d = c
      c = b
      b = (b + ((x << S[i]) | (x >>> (32 - S[i])))) | 0
    }
    a0 = (a0 + a) | 0
    b0 = (b0 + b) | 0
    c0 = (c0 + c) | 0
    d0 = (d0 + d) | 0
  }

  const out = new DataView(new ArrayBuffer(16))
  out.setInt32(0, a0, true)
  out.setInt32(4, b0, true)
  out.setInt32(8, c0, true)
  out.setInt32(12, d0, true)
  let hex = ''
  for (let i = 0; i < 16; i++) hex += out.getUint8(i).toString(16).padStart(2, '0')
  return hex
}

export function md5(data) {
  try {
    return Promise.resolve(md5Hex(data))
  } catch (e) {
    return Promise.reject(e)
  }
}

export default { md5 }
