package database

import (
	"errors"
	"testing"
)

func TestAuthSettingsRollbackOnPersistFailure(t *testing.T) {
	failPersist := func(*AuthSettings) error { return errors.New("disk full") }

	t.Run("SetTOTPPending rolls back on persist failure", func(t *testing.T) {
		a := &AuthSettings{TOTPPending: "PREVSECRET"}
		if err := a.SetTOTPPending("NEWSECRET", failPersist); err == nil {
			t.Fatal("SetTOTPPending swallowed persist error")
		}
		if got := a.GetPendingSecret(); got != "PREVSECRET" {
			t.Fatalf("TOTPPending = %q after failed persist, want %q", got, "PREVSECRET")
		}
		if err := a.SetTOTPPending("", nil); err == nil {
			t.Fatal("SetTOTPPending accepted an empty secret")
		}
	})

	t.Run("ConfirmTOTP restores pending secret on persist failure", func(t *testing.T) {
		a := &AuthSettings{TOTPPending: "PENDINGSECRET"}
		ok, err := a.ConfirmTOTP("123456", "2026-01-01T00:00:00Z", func(string, string) bool { return true }, failPersist)
		if err == nil || ok {
			t.Fatalf("ConfirmTOTP = (%v, %v), want (false, err)", ok, err)
		}
		if a.TOTPEnabledNow() {
			t.Fatal("TOTP stayed enabled after failed persist")
		}
		if got := a.GetPendingSecret(); got != "PENDINGSECRET" {
			t.Fatalf("TOTPPending = %q after rollback, want %q", got, "PENDINGSECRET")
		}
	})
}

func TestEnsureSubscriptionDefaultsRollsBackOnPersistFailure(t *testing.T) {
	s := &SubscriptionSettings{}
	changed, err := EnsureSubscriptionDefaults(s, "dns.example.com", 8443, func(*SubscriptionSettings) error {
		return errors.New("write failed")
	})
	if err == nil || changed {
		t.Fatalf("EnsureSubscriptionDefaults = (%v, %v), want (false, err)", changed, err)
	}
	if s.GetDomain() != "" || s.GetPort() != 0 || s.Snapshot().Enabled {
		t.Fatalf("SubscriptionSettings was not rolled back after persist failure: %+v", s.Snapshot())
	}
}
