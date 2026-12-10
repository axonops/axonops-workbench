const net = require('net')
const fs = require('fs')
const path = require('path')

// The file is a plain script that defines a global, as the app loads it
const source = fs.readFileSync(path.join(__dirname, '..', '..', '..', 'renderer', 'js', 'utils', 'is_ip.js'), 'utf8')
const isIP = new Function(`${source}\nreturn isIP`)()

describe('isIP', () => {
  const cases = [
    '127.0.0.1', '0.0.0.0', '255.255.255.255', '10.1.2.3',
    '256.1.1.1', '1.2.3', '1.2.3.4.5', '01.2.3.4', '1.2.3.04', '-1.2.3.4', '1.2.3.', ' 1.2.3.4', 'localhost', '', 'a.b.c.d',
    '::', '::1', '1::', '2001:db8::1', '2001:0db8:0000:0000:0000:0000:0000:0001', 'FE80::ABCD',
    '1:2:3:4:5:6:7:8', '1:2:3:4:5:6:7::', '::2:3:4:5:6:7:8', '1:2:3:4:5:6:7:8:9', '1:2:3:4:5:6:7',
    '1::2::3', ':::', ':1::2', '1::2:', '12345::1', 'g::1', '1:2:3:4:5:6:7:8::',
    '::ffff:1.2.3.4', '64:ff9b::192.0.2.1', '1:2:3:4:5:6:1.2.3.4', '1:2:3:4:5:6:7:1.2.3.4', '::1.2.3', '::256.1.1.1', '::01.2.3.4', '1.2.3.4::'
  ]

  test.each(cases)('agrees with net.isIP on %p', (input) => {
    expect(isIP(input)).toBe(net.isIP(input))
  })

  test('answers 4, 6 and 0', () => {
    expect(isIP('192.168.1.1')).toBe(4)
    expect(isIP('fe80::1')).toBe(6)
    expect(isIP('example.com')).toBe(0)
  })
})
