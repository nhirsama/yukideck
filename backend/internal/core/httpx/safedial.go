package httpx

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

const defaultMaxSafeRedirects = 5

var (
	// ErrBlockedAddress is returned when a resolved target IP falls into a loopback,
	// private, link-local, CGNAT, or other non-public reserved range.
	ErrBlockedAddress = errors.New("禁止连接回环、内网或保留地址")

	extraBlockedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),       // "This" network (RFC 1122)
		netip.MustParsePrefix("100.64.0.0/10"),   // Shared Address Space / CGNAT / Cloud VPC & Metadata (RFC 6598)
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF Protocol Assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
		netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking / virtual TUN ranges
		netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
		netip.MustParsePrefix("240.0.0.0/4"),     // Reserved & broadcast
		netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 well-known prefix
		netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local-use prefix
		netip.MustParsePrefix("100::/64"),        // Discard-Only (RFC 6666)
		netip.MustParsePrefix("2001:db8::/32"),   // IPv6 Documentation
	}
)

// IsBlockedIP reports whether ip is a loopback, private, link-local, multicast,
// unspecified, CGNAT, or other non-public reserved address. IPv4-mapped IPv6
// addresses (e.g. ::ffff:127.0.0.1) are unmapped before evaluation.
func IsBlockedIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return true
	}
	ip = ip.Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() {
		return true
	}
	for _, pfx := range extraBlockedPrefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// SafeDialer returns a net.Dialer whose Control hook inspects the resolved IP
// immediately prior to connect(2), preventing SSRF and DNS Rebinding bypasses.
func SafeDialer(timeout time.Duration) *net.Dialer {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
		Control:   safeDialControl,
	}
}

func safeDialControl(_ string, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBlockedAddress, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: 无效的目标 IP %q", ErrBlockedAddress, host)
	}
	if IsBlockedIP(ip) {
		return fmt.Errorf("%w (%s)", ErrBlockedAddress, ip.Unmap().String())
	}
	return nil
}

// NewSafeTransport constructs an *http.Transport wired with SafeDialer, TLS 1.2+,
// and Proxy disabled so outbound requests cannot bypass SSRF checks via env proxies.
func NewSafeTransport(timeout time.Duration) *http.Transport {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &http.Transport{
		DialContext:         SafeDialer(timeout).DialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: timeout,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
}

// CheckHTTPSRedirect enforces a maximum redirect count and blocks downgrades to non-HTTPS schemes.
func CheckHTTPSRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= defaultMaxSafeRedirects {
		return errors.New("重定向次数过多")
	}
	if !strings.EqualFold(req.URL.Scheme, "https") {
		return errors.New("重定向目标仅允许使用 https:// 协议")
	}
	return nil
}

// NewSafeHTTPClient constructs an *http.Client backed by NewSafeTransport.
// If checkRedirect is nil, CheckHTTPSRedirect is used by default.
func NewSafeHTTPClient(timeout time.Duration, checkRedirect func(*http.Request, []*http.Request) error) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if checkRedirect == nil {
		checkRedirect = CheckHTTPSRedirect
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     NewSafeTransport(timeout),
		CheckRedirect: checkRedirect,
	}
}
