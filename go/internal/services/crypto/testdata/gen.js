// Generates and verifies the interop fixtures for the Go crypto service using
// the same library and calls as the Electron app.
//
//   NODE_PATH=<dir with node_modules/node-rsa@1.1.1> node gen.js gen > interop.json
//   NODE_PATH=... node gen.js verify go-output.json
//
// The test keys below are throwaway and protect nothing.
//
// encryptText/decryptText are copied from renderer/js/background_processes.js
// (identical to renderer/js/utils/crypto.js apart from logging). Key pairs are
// created with the exact options of @mhmdkrmabd/rsa-keys-generator-node@1.1.0
// (generateKeyPair in its index.js): PKCS#1 PEM for both keys.
//
// node-rsa picks its engine from its environment: from reading its
// detectEnvironment() the Electron renderer and the hidden background window
// are expected to report 'browser' (pure JS OAEP) and plain node 'node'
// (OpenSSL). That was not observed in a running Electron; both are exercised.
const NodeRSA = require('node-rsa')
const crypto = require('crypto')
const zlib = require('zlib')
const fs = require('fs')

const encryptText = (pubKey, text, environment) => {
  let encryptedText = text || ''
  try {
    let rsa = new NodeRSA(pubKey, 'public', {
      encryptionScheme: 'pkcs1_oaep',
      environment
    })
    encryptedText = rsa.encrypt(text).toString('base64')
  } catch (e) {}
  return encryptedText
}

const decryptText = (privKey, text, environment) => {
  let decryptedText = text || ''
  if (!decryptedText)
    return decryptedText
  try {
    let rsa = new NodeRSA(privKey, 'private', {
      encryptionScheme: 'pkcs1_oaep',
      environment
    })
    decryptedText = rsa.decrypt(text).toString('utf8')
  } catch (e) {}
  return decryptedText
}

const gunzip = (b64) => zlib.gunzipSync(Buffer.from(b64, 'base64')).toString()

const keypair = (bits) => crypto.generateKeyPairSync('rsa', {
  modulusLength: bits,
  publicKeyEncoding: { type: 'pkcs1', format: 'pem' },
  privateKeyEncoding: { type: 'pkcs1', format: 'pem' }
})

const spki = (pkcs1Pub) => crypto.createPublicKey(pkcs1Pub).export({ type: 'spki', format: 'pem' })

const plaintexts = (bits) => {
  const max = bits / 8 - 42
  return {
    'one-byte': 'a',
    'ascii-password': 'p@ssw0rd!-Cassandra#1',
    'utf8': 'pässwörd-€-日本語-🔑',
    'exactly-max': 'x'.repeat(max),
    'max-plus-one': 'y'.repeat(max + 1),
    'about-1k': JSON.stringify({ k: 'v'.repeat(1000) }),
    'utf8-across-chunk-boundary': '€'.repeat(Math.ceil(max / 3) + 5),
    'empty': ''
  }
}

const gen = () => {
  const out = {
    generator: { node: process.version, 'node-rsa': require('node-rsa/package.json').version },
    cases: [],
    legacyPlaintextFallback: null
  }
  for (const bits of [1024, 2048]) {
    const kp = keypair(bits)
    const pubs = { pkcs1: kp.publicKey, spki: spki(kp.publicKey) }
    for (const [pubFormat, pub] of Object.entries(pubs)) {
      for (const environment of ['browser', 'node']) {
        for (const [name, text] of Object.entries(plaintexts(bits))) {
          const ct = encryptText(pub, text, environment)
          // pkcs1 public keys cannot be imported by node-rsa's 'public'
          // alias, so the app's encryptText silently returns the plaintext.
          const ok = pubFormat === 'spki'
          if (ok && decryptText(kp.privateKey, ct, environment) !== text && text !== '')
            throw new Error('self-check failed: ' + name)
          if (!ok) {
            if (ct !== text)
              throw new Error('expected plaintext fallback for pkcs1 public key')
            continue
          }
          out.cases.push({ name: `${bits}/${pubFormat}/${environment}/${name}`, bits, environment, publicKey: pub, privateKey: kp.privateKey, plaintext: text, ciphertext: ct })
        }
      }
    }
    // Envelope of the background window: base64(gzip(base64(rsa(text)))).
    const pub = pubs.spki
    for (const environment of ['browser', 'node']) {
      const text = JSON.stringify({ snippets: 'x'.repeat(500) })
      const ct = encryptText(pub, text, environment)
      const blob = zlib.gzipSync(ct, { level: zlib.constants.Z_BEST_COMPRESSION }).toString('base64')
      if (decryptText(kp.privateKey, gunzip(blob), environment) !== text)
        throw new Error('envelope self-check failed')
      out.cases.push({ name: `${bits}/envelope/${environment}`, bits, environment, privateKey: kp.privateKey, plaintext: text, ciphertext: ct, envelope: blob })
    }
    if (bits === 2048) {
      const text = 'plain-secret'
      out.legacyPlaintextFallback = {
        publicKeyPkcs1: kp.publicKey,
        privateKey: kp.privateKey,
        input: text,
        jsEncryptTextResult: encryptText(kp.publicKey, text, 'browser'),
        jsDecryptTextResultOfPlaintext: decryptText(kp.privateKey, text, 'browser')
      }
    }
  }
  return out
}

// Verifies ciphertexts produced by Go: {cases:[{name,bits,privateKey,plaintext,ciphertext,envelope?}]}
const verify = (file) => {
  const input = JSON.parse(fs.readFileSync(file, 'utf8'))
  let failed = 0
  for (const c of input.cases) {
    for (const environment of ['browser', 'node']) {
      const ct = c.envelope ? gunzip(c.envelope) : c.ciphertext
      let got
      try {
        const rsa = new NodeRSA(c.privateKey, 'private', { encryptionScheme: 'pkcs1_oaep', environment })
        got = rsa.decrypt(ct).toString('utf8')
      } catch (e) { got = 'ERROR: ' + e.message }
      const ok = got === c.plaintext
      if (!ok) failed++
      console.log(`${ok ? 'OK  ' : 'FAIL'} ${environment.padEnd(7)} ${c.name}`)
    }
  }
  console.log(failed === 0 ? 'ALL OK' : `${failed} FAILED`)
  process.exit(failed === 0 ? 0 : 1)
}

if (process.argv[2] === 'gen') process.stdout.write(JSON.stringify(gen(), null, 1) + '\n')
else if (process.argv[2] === 'verify') verify(process.argv[3])
else { console.error('usage: gen.js gen | verify <file>'); process.exit(2) }
