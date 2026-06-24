package security

import (
	"fmt"
	"net"
	"net/url"
)

type Validator struct {
	Resolve      func(host string) ([]net.IP, error)
	AllowHTTP    bool
	AllowPrivate bool // dev only: skip private/loopback IP check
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
		// Link-local (e.g. the 169.254.169.254 cloud-metadata endpoint),
		// multicast and unspecified addresses are never valid webhook
		// targets — block them even when AllowPrivate relaxes the dev check.
		if alwaysBlocked(ip) {
			return fmt.Errorf("address %s is never an allowed target", ip)
		}
		if !v.AllowPrivate && !isPublic(ip) {
			return fmt.Errorf("resolves to non-public address %s", ip)
		}
	}
	return nil
}

// alwaysBlocked reports addresses that must be rejected regardless of the
// AllowPrivate dev override. AllowPrivate is meant to permit loopback/RFC1918
// targets for local testing — it should never expose link-local metadata.
func alwaysBlocked(ip net.IP) bool {
	return ip == nil || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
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
