package security

import (
	"fmt"
	"net"
	"net/url"
)

type Validator struct {
	Resolve   func(host string) ([]net.IP, error)
	AllowHTTP bool
}

func NewValidator() *Validator {
	return &Validator{Resolve: net.LookupIP, AllowHTTP: true}
}

func (v *Validator) ValidateURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse url: %w", err)
	}
	if u.Scheme != "https" && !(v.AllowHTTP && u.Scheme == "http") {
		return fmt.Errorf("scheme %q not allowed", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("missing host")
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		ips, err = v.Resolve(host)
		if err != nil {
			return fmt.Errorf("resolve %q: %w", host, err)
		}
		if len(ips) == 0 {
			return fmt.Errorf("no addresses for %q", host)
		}
	}
	for _, ip := range ips {
		if !isPublic(ip) {
			return fmt.Errorf("resolves to non-public address %s", ip)
		}
	}
	return nil
}

func isPublic(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	return true
}
