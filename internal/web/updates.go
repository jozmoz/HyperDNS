package web

import (
	"context"
	"encoding/json"
	"net/http"

	"jozmozdns/internal/httpx"
	"jozmozdns/internal/updater"
)

type updateSystem struct {
	check func(context.Context) (updater.Release, error)
	start func(context.Context, string, bool) (string, error)
}

func (ws *WebServer) handleUpdates(w http.ResponseWriter, r *http.Request) {
	ws.serveUpdates(w, r, updateSystem{updater.Check, updater.Start})
}

func (ws *WebServer) serveUpdates(w http.ResponseWriter, r *http.Request, system updateSystem) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("status") == "1" {
			_ = json.NewEncoder(w).Encode(updater.Status())
			return
		}
		release, err := system.check(r.Context())
		if err != nil {
			httpx.WriteJSONError(w, http.StatusBadGateway, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(release)
	case http.MethodPost:
		body, ok := decodeBodyMap(w, r)
		if !ok {
			return
		}
		if body.Get("target") == "" {
			httpx.WriteJSONError(w, http.StatusBadRequest, "Choose a release first")
			return
		}
		if !ws.reauthCurrentPassword(body.Get("current_password")) {
			httpx.WriteJSONError(w, http.StatusForbidden, "Current password is incorrect")
			return
		}
		if !ws.totpGate(w, body.Get("code")) {
			return
		}
		release, err := system.check(r.Context())
		if err != nil {
			httpx.WriteJSONError(w, http.StatusBadGateway, err.Error())
			return
		}
		if !release.Available || !release.Installable || release.Latest != body.Get("target") {
			httpx.WriteJSONError(w, http.StatusConflict, "No matching installable release. Check for updates again")
			return
		}
		id, err := system.start(r.Context(), release.Latest, false)
		if err != nil {
			httpx.WriteJSONError(w, http.StatusConflict, err.Error())
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(updater.Progress{ID: id, Target: release.Latest, Phase: "queued", Message: "Update queued"})
	default:
		httpx.WriteMethodNotAllowed(w, "GET, POST")
	}
}
