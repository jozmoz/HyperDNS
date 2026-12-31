package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseLDAPServerURL(t *testing.T) {
	valid := []struct {
		raw        string
		wantScheme string
		wantHost   string
	}{
		{"ldaps://directory.example.com:636", "ldaps", "directory.example.com"},
		{"ldap://directory.example.com:389", "ldap", "directory.example.com"},
		{"LDAPS://192.0.2.10:636", "ldaps", "192.0.2.10"},
		{"ldaps://[::1]:636", "ldaps", "::1"},
	}
	for _, tc := range valid {
		scheme, host, err := parseLDAPServerURL(tc.raw)
		if err != nil {
			t.Errorf("parseLDAPServerURL(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if scheme != tc.wantScheme || host != tc.wantHost {
			t.Errorf("parseLDAPServerURL(%q) = (%q, %q), want (%q, %q)", tc.raw, scheme, host, tc.wantScheme, tc.wantHost)
		}
	}

	invalid := []string{
		"",
		"ldapi:///run/JozmozDNS/control.sock",
		"http://directory.example.com:80",
		"ldaps://user:secret@directory.example.com:636",
		"ldaps://",
		"ldaps://directory.example.com:636/dc=example",
		"ldaps://directory.example.com:636?foo=bar",
	}
	for _, raw := range invalid {
		if _, _, err := parseLDAPServerURL(raw); err == nil {
			t.Errorf("parseLDAPServerURL(%q) accepted invalid URL", raw)
		}
	}
}

func TestIsValidLDAPAttr(t *testing.T) {
	for _, good := range []string{"uid", "sAMAccountName", "userPrincipalName", "cn;lang-en", "0.9.2342.19200300.100.1.1"} {
		if !isValidLDAPAttr(good) {
			t.Errorf("isValidLDAPAttr(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{
		"",
		"uid)(|(uid=*",
		"uid=admin",
		"uid ",
		"1.2..3",
		".1.2",
		"1.2.",
		"uid;",
		"-uid",
		strings.Repeat("a", 129),
	} {
		if isValidLDAPAttr(bad) {
			t.Errorf("isValidLDAPAttr(%q) = true, want false", bad)
		}
	}
}

func TestGoLDAPAuthenticatorRejectsUnsafeInputsBeforeDial(t *testing.T) {
	a := GoLDAPAuthenticator{}
	base := LDAPConfig{
		ServerURL: "ldaps://directory.example.invalid:636",
		BaseDN:    "ou=people,dc=example,dc=invalid",
		UserAttr:  "uid",
		Timeout:   time.Second,
	}

	if err := a.Authenticate("alice", "pw", LDAPConfig{}); !errors.Is(err, ErrLDAPDisabled) {
		t.Errorf("unconfigured LDAP = %v, want ErrLDAPDisabled", err)
	}
	if err := a.Authenticate("", "pw", base); err == nil {
		t.Error("empty username accepted")
	}
	if err := a.Authenticate("alice", "", base); err == nil {
		t.Error("empty password accepted")
	}
	if err := a.Authenticate("alice\x00", "pw", base); err == nil {
		t.Error("NUL byte in username accepted")
	}
	if err := a.Authenticate("alice", "pw\x00", base); err == nil {
		t.Error("NUL byte in password accepted")
	}

	injectedAttr := base
	injectedAttr.UserAttr = "uid)(|(uid=*"
	if err := a.Authenticate("alice", "pw", injectedAttr); err == nil {
		t.Error("injected UserAttr accepted")
	}

	ldapiCfg := base
	ldapiCfg.ServerURL = "ldapi:///run/JozmozDNS/control.sock"
	if err := a.Authenticate("alice", "pw", ldapiCfg); err == nil {
		t.Error("ldapi:// scheme accepted")
	}

	emptyBindPass := base
	emptyBindPass.BindDN = "cn=svc,dc=example,dc=invalid"
	emptyBindPass.BindPassword = ""
	if err := a.Authenticate("alice", "pw", emptyBindPass); err == nil {
		t.Error("BindDN with empty BindPassword accepted")
	}
}

func TestSearchTimeLimitClampsSubSecondTimeouts(t *testing.T) {
	if got := searchTimeLimit(500 * time.Millisecond); got != 1 {
		t.Errorf("searchTimeLimit(500ms) = %d, want 1", got)
	}
	if got := searchTimeLimit(0); got != 1 {
		t.Errorf("searchTimeLimit(0) = %d, want 1", got)
	}
	if got := searchTimeLimit(5 * time.Second); got != 5 {
		t.Errorf("searchTimeLimit(5s) = %d, want 5", got)
	}
}

func TestDescribeConnErrScrubsURL(t *testing.T) {
	got := describeConnErr(errors.New("dial ldaps://user:supersecret@directory.example:636: connection refused"))
	if strings.Contains(got, "supersecret") || strings.Contains(got, "directory.example") {
		t.Errorf("describeConnErr leaked URL/credentials: %q", got)
	}
}
