package drivers

import (
	"net"
	"net/netip"
	"syscall"
	"time"

	"yukideck/internal/core/httpx"
	"yukideck/internal/core/messenger"
)

// ErrBlockedAddress aliases httpx.ErrBlockedAddress so driver callers and tests can inspect SSRF blocks.
var ErrBlockedAddress = httpx.ErrBlockedAddress

// IsBlockedIP delegates to the shared httpx SSRF IP classifier.
func IsBlockedIP(ip netip.Addr) bool {
	return httpx.IsBlockedIP(ip)
}

// SafeDialer returns a net.Dialer backed by httpx.SafeDialer whose SSRF block errors are wrapped
// as messenger.PermanentError so the messenger retry loop never retries blocked targets.
func SafeDialer(timeout time.Duration) *net.Dialer {
	d := httpx.SafeDialer(timeout)
	origControl := d.Control
	d.Control = func(network, address string, c syscall.RawConn) error {
		if err := origControl(network, address, c); err != nil {
			return messenger.NewPermanentError(err)
		}
		return nil
	}
	return d
}
