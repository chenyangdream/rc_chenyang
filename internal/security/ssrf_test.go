package security

import (
	"net"
	"testing"
)

func newTestValidator(ips map[string][]string) *Validator {
	v := NewValidator()
	v.Resolve = func(host string) ([]net.IP, error) {
		var out []net.IP
		for _, s := range ips[host] {
			out = append(out, net.ParseIP(s))
		}
		return out, nil
	}
	return v
}

func TestValidateURL(t *testing.T) {
	v := newTestValidator(map[string][]string{
		"vendor.example.com": {"93.184.216.34"},
		"evil.example.com":   {"10.0.0.5"},
		"meta.example.com":   {"169.254.169.254"},
		"nxdomain.example.com": {},
	})
	cases := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"public https", "https://vendor.example.com/webhook", false},
		{"private ip via dns", "https://evil.example.com/x", true},
		{"metadata ip", "https://meta.example.com/x", true},
		{"loopback literal", "https://127.0.0.1/x", true},
		{"private literal", "https://10.1.2.3/x", true},
		{"bad scheme", "file:///etc/passwd", true},
		{"no host", "https:///x", true},
		{"ipv6 loopback literal", "https://[::1]/x", true},
		{"ipv4-mapped private literal", "https://[::ffff:10.0.0.1]/x", true},
		{"unspecified literal", "https://0.0.0.0/x", true},
		{"no addresses", "https://nxdomain.example.com/x", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := v.ValidateURL(c.url)
			if (err != nil) != c.wantErr {
				t.Errorf("ValidateURL(%q) err=%v, wantErr=%v", c.url, err, c.wantErr)
			}
		})
	}
}

func TestValidateURLLiteralPublicIP(t *testing.T) {
	v := NewValidator()
	if err := v.ValidateURL("https://93.184.216.34/x"); err != nil {
		t.Errorf("public literal IP should pass: %v", err)
	}
}

func TestAllowPrivateStillBlocksMetadata(t *testing.T) {
	v := NewValidator()
	v.AllowPrivate = true // dev mode: loopback/RFC1918 permitted
	cases := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"loopback allowed in dev", "http://127.0.0.1:9001/webhook", false},
		{"private allowed in dev", "http://10.0.0.5/webhook", false},
		{"metadata still blocked", "http://169.254.169.254/latest/meta-data", true},
		{"link-local v6 still blocked", "http://[fe80::1]/x", true},
		{"unspecified still blocked", "http://0.0.0.0/x", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := v.ValidateURL(c.url)
			if (err != nil) != c.wantErr {
				t.Errorf("ValidateURL(%q) err=%v, wantErr=%v", c.url, err, c.wantErr)
			}
		})
	}
}

func TestAllowHTTPFalse(t *testing.T) {
	v := NewValidator()
	v.AllowHTTP = false
	v.Resolve = func(host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}

	// http:// must be rejected when AllowHTTP=false
	if err := v.ValidateURL("http://vendor.example.com/x"); err == nil {
		t.Error("expected error for http:// with AllowHTTP=false, got nil")
	}

	// https:// must still be accepted — only the scheme gate fired
	if err := v.ValidateURL("https://vendor.example.com/x"); err != nil {
		t.Errorf("https:// should pass with AllowHTTP=false: %v", err)
	}
}
