package main

import (
	"strings"
	"testing"
)

func TestResolveBindHost_AWSNATCases(t *testing.T) {
	// Simulate an AWS EC2 instance whose only local NIC IP is 172.31.12.34,
	// while its public Elastic IP 54.210.10.20 is translated via AWS IGW NAT.
	awsLocal := map[string]bool{
		"127.0.0.1":    true,
		"::1":          true,
		"172.31.12.34": true,
	}
	isAWSLocal := func(ip string) bool { return awsLocal[ip] }

	t.Run("fresh start with public-ip only keeps wildcard 0.0.0.0", func(t *testing.T) {
		bind, changed, warn := resolveBindHost("", "0.0.0.0", "54.210.10.20", isAWSLocal)
		if bind != "0.0.0.0" {
			t.Fatalf("bind = %q, want 0.0.0.0", bind)
		}
		if changed {
			t.Errorf("changed = true, want false")
		}
		if warn != "" {
			t.Errorf("unexpected warning: %s", warn)
		}
	})

	t.Run("explicit non-local public IP from legacy systemd unit falls back to 0.0.0.0", func(t *testing.T) {
		bind, changed, warn := resolveBindHost("54.210.10.20", "0.0.0.0", "54.210.10.20", isAWSLocal)
		if bind != "0.0.0.0" {
			t.Fatalf("bind = %q, want 0.0.0.0", bind)
		}
		if changed {
			t.Errorf("changed = true, want false (currentBind was already 0.0.0.0)")
		}
		if !strings.Contains(warn, "54.210.10.20") || !strings.Contains(warn, "NAT") {
			t.Errorf("expected NAT fallback warning naming 54.210.10.20, got %q", warn)
		}
	})

	t.Run("upgraded BoltDB with legacy persisted non-local BindHost self-heals to 0.0.0.0", func(t *testing.T) {
		bind, changed, warn := resolveBindHost("", "54.210.10.20", "54.210.10.20", isAWSLocal)
		if bind != "0.0.0.0" {
			t.Fatalf("bind = %q, want 0.0.0.0", bind)
		}
		if !changed {
			t.Errorf("changed = false, want true so repaired BindHost is persisted to DB")
		}
		if !strings.Contains(warn, "54.210.10.20") {
			t.Errorf("expected repair warning naming legacy bind host, got %q", warn)
		}
	})

	t.Run("explicit private VPC interface IP is honored", func(t *testing.T) {
		bind, changed, warn := resolveBindHost("172.31.12.34", "0.0.0.0", "54.210.10.20", isAWSLocal)
		if bind != "172.31.12.34" {
			t.Fatalf("bind = %q, want 172.31.12.34", bind)
		}
		if !changed {
			t.Errorf("changed = false, want true")
		}
		if warn != "" {
			t.Errorf("unexpected warning: %s", warn)
		}
	})

	t.Run("explicit wildcard and loopback are honored", func(t *testing.T) {
		for _, want := range []string{"0.0.0.0", "::", "127.0.0.1", "::1"} {
			bind, _, warn := resolveBindHost(want, "", "54.210.10.20", isAWSLocal)
			if bind != want {
				t.Errorf("resolveBindHost(%q) = %q, want %q", want, bind, want)
			}
			if warn != "" {
				t.Errorf("resolveBindHost(%q) unexpected warning: %s", want, warn)
			}
		}
	})
}

func TestResolveBindHost_DirectNICServer(t *testing.T) {
	// Direct VPS where public IP 198.51.100.42 is directly assigned to eth0.
	directLocal := map[string]bool{
		"127.0.0.1":     true,
		"198.51.100.42": true,
	}
	isDirectLocal := func(ip string) bool { return directLocal[ip] }

	t.Run("explicit local public IP bind is preserved", func(t *testing.T) {
		bind, changed, warn := resolveBindHost("198.51.100.42", "0.0.0.0", "198.51.100.42", isDirectLocal)
		if bind != "198.51.100.42" || !changed || warn != "" {
			t.Fatalf("got (%q, %v, %q), want (198.51.100.42, true, \"\")", bind, changed, warn)
		}
	})

	t.Run("default wildcard 0.0.0.0 stays 0.0.0.0 when no -bind flag given", func(t *testing.T) {
		bind, changed, warn := resolveBindHost("", "0.0.0.0", "198.51.100.42", isDirectLocal)
		if bind != "0.0.0.0" || changed || warn != "" {
			t.Fatalf("got (%q, %v, %q), want (0.0.0.0, false, \"\")", bind, changed, warn)
		}
	})

	t.Run("empty currentBind initializes to 0.0.0.0", func(t *testing.T) {
		bind, changed, warn := resolveBindHost("", "", "198.51.100.42", isDirectLocal)
		if bind != "0.0.0.0" || !changed || warn != "" {
			t.Fatalf("got (%q, %v, %q), want (0.0.0.0, true, \"\")", bind, changed, warn)
		}
	})
}

func TestLocalInterfaceIPs_ContainsLoopback(t *testing.T) {
	ips, err := localInterfaceIPs()
	if err != nil {
		t.Fatalf("localInterfaceIPs: %v", err)
	}
	if !ips["127.0.0.1"] && !ips["::1"] {
		t.Fatalf("expected loopback IP in local interfaces, got %v", ips)
	}
	if ips["203.0.113.50"] {
		t.Fatalf("TEST-NET-3 documentation IP 203.0.113.50 should not be assigned locally")
	}
}

func TestUnavailableRestrictedBind(t *testing.T) {
	for _, tc := range [][2]string{{"192.0.2.88", "0.0.0.0"}, {"", "192.0.2.88"}, {"missing.example", ""}} {
		got, _, warn := resolveBindHost(tc[0], tc[1], "198.51.100.42", func(string) bool { return false })
		if warn == "" || got == "0.0.0.0" || got == "" {
			t.Fatalf("%v unexpectedly widened to %q (%s)", tc, got, warn)
		}
	}
}
