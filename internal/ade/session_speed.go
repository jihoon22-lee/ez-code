package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func (s *State) sessionSpeedRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	mux.HandleFunc("POST /api/sessions/{key}/speed", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		if p.Protocol != protocolOMPACP {
			http.Error(w, "속도 티어 전환은 OMP ACP 세션에서만 지원합니다.", http.StatusBadRequest)
			return
		}
		var in struct {
			Tier string `json:"tier"`
		}
		if !input(w, r, &in) {
			return
		}
		tier := strings.ToLower(strings.TrimSpace(in.Tier))
		switch tier {
		case "standard", "fast", "ultrafast":
		default:
			http.Error(w, "tier는 standard, fast, ultrafast 중 하나여야 합니다.", http.StatusBadRequest)
			return
		}
		rawReq, _ := json.Marshal(obj{"tier": tier})
		resp, err := p.requestAgentAdapter(r.Context(), http.MethodPost, "/api/session/"+url.PathEscape(row.Native)+"/speed", bytes.NewReader(rawReq))
		if err != nil {
			var ne *nativeHTTPError
			if errors.As(err, &ne) {
				http.Error(w, ne.detail, ne.status)
				return
			}
			http.Error(w, "속도 티어를 변경하지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		var wrapped struct {
			Data obj `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&wrapped); err != nil || wrapped.Data == nil {
			writeJSON(w, obj{"ok": true, "tier": tier})
			return
		}
		writeJSON(w, wrapped.Data)
	})
}
