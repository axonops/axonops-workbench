const fs = require('fs')
const path = require('path')
const crypto = require('crypto')

// The adapter is an ES module for the bundle; its exports are read here as plain functions
const source = fs.readFileSync(path.join(__dirname, '..', '..', '..', 'renderer', 'bundle', 'adapters', 'hash-wasm.js'), 'utf8')
  .replace(/^export default .*$/m, '')
  .replace(/^export /gm, '')
// jsdom has no TextEncoder; WebKit does
const { md5, md5Hex } = new Function('TextEncoder', `${source}\nreturn { md5, md5Hex }`)(require('util').TextEncoder)

const nodeMD5 = (data) => crypto.createHash('md5').update(data).digest('hex')

describe('hash-wasm adapter md5', () => {
  test.each([
    ['', 'd41d8cd98f00b204e9800998ecf8427e'],
    ['a', '0cc175b9c0f1b6a831c399e269772661'],
    ['abc', '900150983cd24fb0d6963f7d28e17f72'],
    ['message digest', 'f96b697d7cb7938d525a2f31aaf161d0'],
    ['12345678901234567890123456789012345678901234567890123456789012345678901234567890', '57edf4a22be3c955ac49da2e2107b67a']
  ])('gives the RFC 1321 digest of %p', (text, want) => {
    expect(md5Hex(text)).toBe(want)
  })

  test('matches Node across block boundaries and UTF-8 text', () => {
    for (let n = 0; n < 200; n++) {
      const text = 'é'.repeat(n % 7) + 'x'.repeat(n)
      expect(md5Hex(text)).toBe(nodeMD5(Buffer.from(text, 'utf8')))
    }
  })

  test('takes bytes as well as text', () => {
    const bytes = new Uint8Array([0, 1, 2, 250, 255])
    expect(md5Hex(bytes)).toBe(nodeMD5(Buffer.from(bytes)))
  })

  test('answers a promise, as hash-wasm does', async () => {
    await expect(md5('{"keyspace":"system"}')).resolves.toBe(nodeMD5('{"keyspace":"system"}'))
  })
})
