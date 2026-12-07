package job

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// ErrAddressDenied means an executor URL must not receive the access token.
// The allowlist cannot override this for link-local or metadata destinations.
var ErrAddressDenied = errors.New("executor address is not allowed")

// AddressPolicy is the process-wide check applied before any executor call.
// An empty allowlist permits every host that is not link-local, metadata,
// unspecified, or multicast. DenyLoopback additionally blocks 127.0.0.0/8 and
// ::1 unless an allowlist entry explicitly names that host or CIDR.
// Lookup, when set, replaces DNS. Tests use it to prove a name is refused
// before a connection is opened.
type AddressPolicy struct {
	DenyLoopback bool
	rejectAll    bool
	entries      []allowEntry
	Lookup       func(ctx context.Context, host string) ([]net.IP, error)
}

type allowEntry struct {
	host string
	cidr *net.IPNet
}

// ParseAddressPolicy parses a comma-separated list of hostnames, IPs, and CIDRs.
// Link-local and metadata entries are rejected so they cannot be opted back in.
func ParseAddressPolicy(allowlist string, denyLoopback bool) (AddressPolicy, error) {
	p := AddressPolicy{DenyLoopback: denyLoopback}
	for _, part := range strings.Split(allowlist, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		entry, err := parseAllowEntry(part)
		if err != nil {
			return AddressPolicy{}, err
		}
		p.entries = append(p.entries, entry)
	}
	return p, nil
}

// RejectAllAddresses fails every destination closed. Startup uses it only when
// the allowlist failed to parse after Validate should already have refused it.
func RejectAllAddresses() AddressPolicy {
	return AddressPolicy{rejectAll: true, DenyLoopback: true}
}

func parseAllowEntry(s string) (allowEntry, error) {
	if strings.Contains(s, "/") {
		ip, network, err := net.ParseCIDR(s)
		if err != nil {
			return allowEntry{}, fmt.Errorf("ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST %q: %w", s, err)
		}
		if hardDenied(ip) || (network.IP != nil && hardDenied(network.IP)) {
			return allowEntry{}, fmt.Errorf("ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST %q is link-local, metadata, or unspecified and cannot be allowed", s)
		}
		return allowEntry{cidr: network}, nil
	}
	if ip := net.ParseIP(s); ip != nil {
		if hardDenied(ip) {
			return allowEntry{}, fmt.Errorf("ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST %q is link-local, metadata, or unspecified and cannot be allowed", s)
		}
		bits := "128"
		if ip.To4() != nil {
			bits = "32"
		}
		// ParseCIDR canonicalizes IPv4 to 4 bytes so Contains matches later.
		_, network, err := net.ParseCIDR(ip.String() + "/" + bits)
		if err != nil {
			return allowEntry{}, fmt.Errorf("ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST %q: %w", s, err)
		}
		return allowEntry{cidr: network}, nil
	}
	host := strings.TrimSuffix(strings.ToLower(s), ".")
	if host == "" || strings.ContainsAny(host, " /\\") || metadataHost(host) {
		return allowEntry{}, fmt.Errorf("ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST %q is not a host or CIDR", s)
	}
	return allowEntry{host: host}, nil
}

// CheckURL rejects a URL before it is stored or dialed.
// Names that are not literals are checked again after DNS in DialContext.
func (p AddressPolicy) CheckURL(raw string) error {
	if p.rejectAll {
		return ErrAddressDenied
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("address %q must be an absolute http(s) URL", raw)
	}
	host := u.Hostname()
	if metadataHost(host) {
		return ErrAddressDenied
	}
	if ip := net.ParseIP(host); ip != nil {
		return p.vetIPs(host, []net.IP{ip})
	}
	if len(p.entries) == 0 || p.hostAllowed(host) || p.hasCIDR() {
		return nil
	}
	return ErrAddressDenied
}

// CheckManualAddresses applies CheckURL to a manual registration list.
func (p AddressPolicy) CheckManualAddresses(list string) error {
	for _, addr := range ManualAddresses(list) {
		if err := p.CheckURL(addr); err != nil {
			return err
		}
	}
	return nil
}

// DialContext resolves the host, refuses denied addresses, and dials a checked IP.
// Dialing the resolved IP avoids a DNS rebinding between the check and the connect.
func (p AddressPolicy) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrAddressDenied
	}
	ips, err := p.lookupIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	if err := p.vetIPs(host, ips); err != nil {
		return nil, err
	}
	var dialer net.Dialer
	var last error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(canonicalIP(ip).String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	if last == nil {
		return nil, ErrAddressDenied
	}
	return nil, last
}

func (p AddressPolicy) lookupIPs(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	if p.Lookup != nil {
		ips, err := p.Lookup(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, ErrAddressDenied
		}
		return ips, nil
	}
	resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(resolved))
	for _, addr := range resolved {
		if addr.IP != nil {
			ips = append(ips, addr.IP)
		}
	}
	if len(ips) == 0 {
		return nil, ErrAddressDenied
	}
	return ips, nil
}

func (p AddressPolicy) vetIPs(host string, ips []net.IP) error {
	if p.rejectAll || metadataHost(host) || len(ips) == 0 {
		return ErrAddressDenied
	}
	for _, ip := range ips {
		if hardDenied(ip) {
			return ErrAddressDenied
		}
	}
	if len(p.entries) == 0 {
		if p.DenyLoopback {
			for _, ip := range ips {
				if canonicalIP(ip).IsLoopback() {
					return ErrAddressDenied
				}
			}
		}
		return nil
	}
	if p.hostAllowed(host) {
		return nil
	}
	for _, ip := range ips {
		if !p.ipAllowed(ip) {
			return ErrAddressDenied
		}
	}
	return nil
}

func (p AddressPolicy) hostAllowed(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	for _, e := range p.entries {
		if e.host != "" && e.host == h {
			return true
		}
	}
	return false
}

func (p AddressPolicy) hasCIDR() bool {
	for _, e := range p.entries {
		if e.cidr != nil {
			return true
		}
	}
	return false
}

func (p AddressPolicy) ipAllowed(ip net.IP) bool {
	ip = canonicalIP(ip)
	for _, e := range p.entries {
		if e.cidr != nil && e.cidr.Contains(ip) {
			return true
		}
	}
	return false
}

func canonicalIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

func hardDenied(ip net.IP) bool {
	ip = canonicalIP(ip)
	if ip == nil || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if ip.Equal(net.IPv4bcast) {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 0 {
		return true
	}
	if ip.Equal(net.ParseIP("100.100.100.200")) || ip.Equal(net.ParseIP("fd00:ec2::254")) {
		return true
	}
	return false
}

func metadataHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	switch h {
	case "metadata.google.internal", "metadata.tencentyun.com":
		return true
	default:
		return strings.HasSuffix(h, ".metadata.google.internal")
	}
}
