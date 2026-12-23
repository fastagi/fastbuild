package ratelimit

import (
	"net/netip"

	"github.com/gin-gonic/gin"
)

// ipv6ClientPrefixBits is the network size one IPv6 customer is normally assigned. A single client
// controls every address inside it, so a per-address limit would hand it 2^64 separate budgets.
const ipv6ClientPrefixBits = 64

// ClientNetwork returns the rate-limit identity of the request's client address: the address
// itself for IPv4, and the enclosing /64 network for IPv6. Use it instead of c.ClientIP() wherever
// a limit is keyed by client address.
func ClientNetwork(c *gin.Context) string {
	return NetworkOf(c.ClientIP())
}

// NetworkOf maps a client address to its rate-limit identity. A value that is not an IP address is
// returned unchanged, so an unparseable address still gets one stable bucket.
func NetworkOf(clientIP string) string {
	addr, err := netip.ParseAddr(clientIP)
	if err != nil {
		return clientIP
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}
	prefix, err := addr.Prefix(ipv6ClientPrefixBits)
	if err != nil {
		return addr.String()
	}
	return prefix.String()
}
