package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"jozmozdns/internal/service/acme"
)

// Hold the initial directory request until the test releases it. A local HTTP
// error ends the operation without creating an ACME account or placing an order.
func holdBootIssuance(t *testing.T) (*WebServer, func()) {
	t.Helper()
	ws, _, cleanup := setupTestWebServer(t)
	t.Cleanup(cleanup)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	directory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		http.Error(w, "local test directory", http.StatusBadRequest)
	}))
	t.Cleanup(directory.Close)
	ws.acmeManager = acme.NewManager(directory.URL+"/dir", "boot@example.com", t.TempDir(), nil)
	ws.tlsSettings.Domain = "panel.example"
	ws.tlsSettings.CertPath = ""
	ws.tlsSettings.KeyPath = ""
	stop := sync.OnceFunc(func() {
		close(release)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("boot issuance did not finish")
		}
	})
	t.Cleanup(stop)
	go func() {
		defer close(done)
		ws.StartACMEIfNeeded()
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("boot issuance stopped before contacting the test directory")
	case <-time.After(5 * time.Second):
		t.Fatal("no directory request while booting")
	}
	return ws, stop
}

func TestBootACMEHoldsAndReleasesGate(t *testing.T) {
	ws, stop := holdBootIssuance(t)
	if !ws.acmeRunning.Load() || !ws.acmeManager.State().Running {
		t.Fatal("boot request reached the directory without holding the issuance gate")
	}
	stop()
	if ws.acmeRunning.Load() || ws.acmeManager.State().Running {
		t.Fatal("failed boot request did not release the issuance gate")
	}
}

func TestSaveDuringBootRejectsDuplicateACMEIssuance(t *testing.T) {
	ws, _ := holdBootIssuance(t)
	issuing, detail := ws.startACMEIssuance("panel.example", "panel@example.com", "panel")
	if issuing || !strings.Contains(detail, "already running") {
		t.Fatalf("expected a busy response during startup, got issuing=%v, detail=%q", issuing, detail)
	}
	if !ws.acmeRunning.Load() || !ws.acmeManager.State().Running {
		t.Fatal("a rejected save disrupted the boot issuance")
	}
}
