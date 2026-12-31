package web

import (
	"context"
	"net/http"
	"testing"

	"jozmozdns/internal/updater"
)

func TestUpdateAccessAndConfirmation(t *testing.T) {
	ws, h, tok, cleanup := authedServer(t)
	defer cleanup()
	const path = "/api/settings/updates"
	if w := authedGet(t, h, path+"?status=1", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status %d", w.Code)
	}
	if w := authedGet(t, h, path+"?status=1", ws.settings.GetAPIKey()); w.Code != http.StatusUnauthorized {
		t.Fatalf("master key unexpectedly authorized: %d", w.Code)
	}
	if w := postJSON(t, h, path, `{}`, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous update %d", w.Code)
	}
	if w := authedGet(t, h, path+"?status=1", tok); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d", w.Code)
	}
	if w := postJSON(t, h, path, `{"target":"v3.0.0"}`, tok); w.Code != http.StatusForbidden {
		t.Fatalf("missing password %d", w.Code)
	}
	started := 0
	fake := updateSystem{
		check: func(context.Context) (updater.Release, error) {
			return updater.Release{Current: "v2.8.1", Latest: "v3.0.0", Available: true, Installable: true}, nil
		},
		start: func(_ context.Context, tag string, wait bool) (string, error) {
			if tag != "v3.0.0" || wait {
				t.Fatal("unconfirmed or blocking update")
			}
			started++
			return "123", nil
		},
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ws.serveUpdates(w, r, fake) })
	if w := authedGet(t, handler, path, tok); w.Code != 200 || decodeBody(t, w)["latest"] != "v3.0.0" {
		t.Fatal("check failed")
	}
	for _, tc := range []struct {
		tag  string
		want int
	}{{"v2.8.2", 409}, {"v3.0.0", 202}} {
		w := postJSON(t, handler, path, `{"target":"`+tc.tag+`","current_password":"`+testAdminPassword+`"}`, tok)
		if w.Code != tc.want {
			t.Fatalf("confirmation %s: %d %s", tc.tag, w.Code, w.Body.String())
		}
	}
	if started != 1 {
		t.Fatalf("started %d jobs", started)
	}
}
