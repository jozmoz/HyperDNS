package main

import (
	"fmt"
	"net"
	"strings"
)

// localInterfaceIPs returns the canonical string form of every IP address
// currently assigned to a local network interface on this host.
func localInterfaceIPs() (map[string]bool, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	local := make(map[string]bool, len(addrs))
	for _, addr := range addrs {
		var ip net.IP
		switch v := addr.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			local[v4.String()] = true
		} else {
			local[ip.String()] = true
		}
	}
	return local, nil
}

// isAlwaysBindableHost reports whether host is a wildcard or loopback address
// that does not require matching a non-loopback NIC address.
func isAlwaysBindableHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "", "0.0.0.0", "::", "127.0.0.1", "::1", "localhost":
		return true
	}
	if ip := net.ParseIP(strings.TrimSpace(host)); ip != nil {
		return ip.IsUnspecified() || ip.IsLoopback()
	}
	return false
}

// canonicalBindHost normalizes IP literals so comparisons like "0:0:0:0:0:0:0:1"
// or IPv4-mapped IPv6 addresses match local interface entries cleanly.
func canonicalBindHost(host string) string {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return ""
	}
	if ip := net.ParseIP(trimmed); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return v4.String()
		}
		return ip.String()
	}
	return trimmed
}

// resolveBindHost chooses a bind address that actually exists on a local
// network interface (or wildcard 0.0.0.0) without ever altering PublicIP.
//
// On cloud NAT platforms such as AWS EC2, the public Elastic/WAN IP is
// translated to a private RFC1918 interface address (e.g. 172.31.x.x) and is
// never assigned to any local NIC. Binding sockets to that public IP fails with
// EADDRNOTAVAIL (or silently never receives NAT-translated packets even when
// ip_nonlocal_bind is enabled).
//
// Rules:
//   - An explicit -bind/-host flag is honored when it is wildcard, loopback, or
//     assigned to a local interface. If it names a non-local IP (such as a
//     public NAT IP carried over from a legacy systemd unit), fall back to
//     "0.0.0.0" and return a warning.
//   - Without an explicit flag, keep currentBind if it is wildcard, loopback, or
//     assigned locally. Never copy publicIP into bindHost automatically.
//   - If a persisted currentBind is non-local (for example, an upgraded BoltDB
//     saved by an earlier release on AWS EC2), self-heal it to "0.0.0.0" and
//     report changed=true so the repaired bind address is persisted.
func resolveBindHost(explicitBind, currentBind, publicIP string, isLocal func(string) bool) (bindHost string, changed bool, warning string) {
	explicit := canonicalBindHost(explicitBind)
	current := canonicalBindHost(currentBind)
	pub := canonicalBindHost(publicIP)

	canBind := func(host string) bool {
		if isAlwaysBindableHost(host) {
			return true
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return false
		}
		if isLocal == nil {
			return false
		}
		return isLocal(canonicalBindHost(ip.String()))
	}

	if explicit != "" {
		if canBind(explicit) {
			return explicit, explicit != current, ""
		}
		warn := fmt.Sprintf("requested bind host %q is not assigned to any local network interface (cloud/AWS NAT detected); falling back to \"0.0.0.0\" while keeping advertised public IP %q", explicit, pub)
		return "0.0.0.0", current != "0.0.0.0", warn
	}

	if current == "" {
		return "0.0.0.0", currentBind != "0.0.0.0", ""
	}

	if canBind(current) {
		return current, current != currentBind, ""
	}

	warn := fmt.Sprintf("persisted bind host %q is not assigned to any local network interface (cloud/AWS NAT detected); repairing bind host to \"0.0.0.0\" while keeping advertised public IP %q", current, pub)
	return "0.0.0.0", true, warn
}
