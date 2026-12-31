package netutil

import (
	"net"
	"strconv"
	"strings"
)

// WebOrigin formats an advertised HTTP(S) origin, including IPv6 literals.
// Empty means the operator has not configured an address yet.
func WebOrigin(host string, port int, https bool) string {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return ""
	}
	scheme, standard := "http", 80
	if https {
		scheme, standard = "https", 443
	}
	if port > 0 && port != standard {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}
