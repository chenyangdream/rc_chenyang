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
