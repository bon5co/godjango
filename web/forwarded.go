package web

import (
	"net/netip"
	"strings"
)

// forwardedClient is the client address an X-Forwarded-For header names. Every
// proxy appends the address it accepted the connection from, so the header is
// read from the right, and the first entry outside the trusted networks is the
// client. What stands left of it was sent by the client and is never read.
//
// It reports false when an entry that has to be read is not an address, or
// every entry is trusted. The address of the peer then stands.
func forwardedClient(header string, trusted []netip.Prefix) (netip.Addr, bool) {
	for {
		comma := strings.LastIndexByte(header, ',')
		address, ok := forwardedAddress(strings.TrimSpace(header[comma+1:]))
		if !ok {
			return netip.Addr{}, false
		}
		if !prefixContains(trusted, address) {
			return address, true
		}
		if comma < 0 {
			return netip.Addr{}, false
		}
		header = header[:comma]
	}
}

// forwardedAddress reads one entry of X-Forwarded-For: an address,
// address:port, [v6] or [v6]:port.
func forwardedAddress(entry string) (netip.Addr, bool) {
	if address, err := netip.ParseAddr(entry); err == nil {
		return address.Unmap(), true
	}
	if withPort, err := netip.ParseAddrPort(entry); err == nil {
		return withPort.Addr().Unmap(), true
	}
	inner, opened := strings.CutPrefix(entry, "[")
	inner, closed := strings.CutSuffix(inner, "]")
	if !opened || !closed {
		return netip.Addr{}, false
	}
	address, err := netip.ParseAddr(inner)
	if err != nil || !address.Is6() {
		return netip.Addr{}, false
	}
	return address.Unmap(), true
}
