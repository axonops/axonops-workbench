/**
 * Same answer as Node's `net.isIP`, without Node (zone IDs are not accepted)
 * Returns `6` if input is an IPv6 address
 * Returns `4` if input is an IPv4 address in dot-decimal notation with no leading zeroes
 * Otherwise, returns 0
 */
const isIP = (() => {
  const octet = '(?:25[0-5]|2[0-4]\\d|1\\d\\d|[1-9]?\\d)',
    ipv4 = new RegExp(`^${octet}(?:\\.${octet}){3}$`),
    group = /^[0-9a-f]{1,4}$/i

  let isIPv6 = (text) => {
    // An embedded IPv4 tail takes the place of the last two groups
    let lastColon = text.lastIndexOf(':')

    if (lastColon < 0)
      return false

    if (text.includes('.')) {
      if (!ipv4.test(text.slice(lastColon + 1)))
        return false

      text = `${text.slice(0, lastColon + 1)}0:0`
    }

    let parts = text.split('::')

    if (parts.length > 2)
      return false

    if (parts.length == 1) {
      let groups = text.split(':')

      return groups.length == 8 && groups.every((g) => group.test(g))
    }

    let groups = parts.flatMap((part) => part == '' ? [] : part.split(':'))

    // `::` stands for at least one group
    return groups.length <= 7 && groups.every((g) => group.test(g))
  }

  return (input) => {
    input = `${input}`

    if (ipv4.test(input))
      return 4

    return isIPv6(input) ? 6 : 0
  }
})()
