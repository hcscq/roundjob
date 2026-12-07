package job

import (
	"context"
	"net"
	"testing"
)

func TestAddressPolicyRejectsMetadataAndLinkLocal(t *testing.T) {
	p, err := ParseAddressPolicy("", false)
	if err != nil {
		t.Fatal(err)
	}
	denied := []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://169.254.169.254",
		"http://[fd00:ec2::254]/",
		"http://[::ffff:169.254.169.254]/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://Metadata.Google.Internal/",
		"http://metadata.tencentyun.com/",
		"http://100.100.100.200/",
		"http://0.0.0.0/",
		"http://0.1.2.3/",
		"http://255.255.255.255/",
		"http://224.0.0.1/",
	}
	for _, addr := range denied {
		if err := p.CheckURL(addr); err == nil {
			t.Fatalf("accepted %s", addr)
		}
	}
	for _, addr := range []string{"http://10.0.0.8:9999/", "http://exec.internal:9999/run", "http://127.0.0.1:9999/"} {
		if err := p.CheckURL(addr); err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
	}
}

func TestAddressPolicyAllowlistCannotOverrideMetadata(t *testing.T) {
	if _, err := ParseAddressPolicy("169.254.169.254/32,10.0.0.0/8", true); err == nil {
		t.Fatal("link-local CIDR must not be an allowlist entry")
	}
	if _, err := ParseAddressPolicy("metadata.google.internal", false); err == nil {
		t.Fatal("metadata hostname must not be an allowlist entry")
	}
	p, err := ParseAddressPolicy("10.0.0.0/8,exec.internal", true)
	if err != nil {
		t.Fatal(err)
	}
	// Even a hand-built entry cannot punch through the hard deny.
	_, network, err := net.ParseCIDR("169.254.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	p.entries = append(p.entries, allowEntry{cidr: network})
	if err := p.CheckURL("http://169.254.169.254/"); err == nil {
		t.Fatal("allowlist overrode link-local")
	}
	if err := p.CheckURL("http://8.8.8.8/"); err == nil {
		t.Fatal("public address outside the allowlist")
	}
	if err := p.CheckURL("http://10.1.2.3:9999/"); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckURL("http://exec.internal:9999/"); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckURL("http://other.internal:9999/"); err != nil {
		t.Fatal("a CIDR entry defers name checks to dial time")
	}
	if err := p.CheckURL("http://127.0.0.1:9999/"); err == nil {
		t.Fatal("loopback is outside the allowlist")
	}
}

func TestAddressPolicyDialPinsDeniedResolution(t *testing.T) {
	p, err := ParseAddressPolicy("10.0.0.0/8", true)
	if err != nil {
		t.Fatal(err)
	}
	p.Lookup = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.1.0.5"), net.ParseIP("169.254.169.254")}, nil
	}
	_, err = p.DialContext(context.Background(), "tcp", "evil.test:9999")
	if err == nil {
		t.Fatal("mixed DNS answer should be refused before dial")
	}
	p.Lookup = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("8.8.8.8")}, nil
	}
	if _, err := p.DialContext(context.Background(), "tcp", "evil.test:9999"); err == nil {
		t.Fatal("resolved IP outside the allowlist")
	}
}

func TestProductionLoopbackDeniedUnlessAllowlisted(t *testing.T) {
	p, err := ParseAddressPolicy("", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.CheckURL("http://127.0.0.1:9999/"); err == nil {
		t.Fatal("empty allowlist with DenyLoopback must refuse loopback")
	}
	if err := p.CheckURL("http://[::1]/"); err == nil {
		t.Fatal("ipv6 loopback")
	}
	explicit, err := ParseAddressPolicy("127.0.0.0/8", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := explicit.CheckURL("http://127.0.0.1:9999/"); err != nil {
		t.Fatal(err)
	}
	if err := explicit.CheckURL("http://169.254.169.254/"); err == nil {
		t.Fatal("explicit loopback allowlist must not permit metadata")
	}
}
