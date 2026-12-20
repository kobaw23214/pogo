//go:build !linux

package webegress

import "net/netip"

// announceARP is Linux's; elsewhere there is nothing to tell.
func announceARP(string, netip.Addr) error { return nil }
