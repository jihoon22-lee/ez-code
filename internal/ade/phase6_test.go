package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestI18nErrorCodesContractAndParams(t *testing.T) {
	if !slices.Contains(daemonFeatures, "i18n-codes-v1") {
		t.Fatal("daemonFeatures missing i18n-codes-v1")
	}
	// Like error-codes-v1, a new Gateway must keep working with older Daemons without i18n-codes-v1.
	if slices.Contains(gatewayFeatures, "i18n-codes-v1") {
		t.Fatal("gatewayFeatures must not require i18n-codes-v1")
	}

	w := httptest.NewRecorder()
	refuseWithCodeParams(w, codeProviderOffline, "Provider가 오프라인입니다. 설정에서 시작하세요.", http.StatusConflict, map[string]string{"provider": "opencode"})
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d", w.Code)
	}
	if w.Header().Get(errorCodeHeader) != codeProviderOffline {
		t.Fatalf("Ez-Error = %q", w.Header().Get(errorCodeHeader))
	}
	var gotParams map[string]string
	if err := json.Unmarshal([]byte(w.Header().Get(errorParamsHeader)), &gotParams); err != nil {
		t.Fatalf("invalid Ez-Error-Params %q: %v", w.Header().Get(errorParamsHeader), err)
	}
	if gotParams["provider"] != "opencode" {
		t.Fatalf("params = %+v", gotParams)
	}
	if strings.TrimSpace(w.Body.String()) != "Provider가 오프라인입니다. 설정에서 시작하세요." {
		t.Fatalf("body = %q", w.Body.String())
	}
}

func TestAdmitOfflineProviderSendsStructuredErrorCode(t *testing.T) {
	s := newState()
	s.controls = map[string]*providerControl{"oc": {lifecycle: "stopped"}}
	w := httptest.NewRecorder()
	if p, rel := s.admit(w, "oc"); p != nil || rel != nil {
		t.Fatal("expected offline provider refusal")
	}
	if w.Code != http.StatusConflict || w.Header().Get(errorCodeHeader) != codeProviderOffline {
		t.Fatalf("got status=%d code=%q body=%q", w.Code, w.Header().Get(errorCodeHeader), w.Body.String())
	}
	if !strings.Contains(w.Header().Get(errorParamsHeader), `"provider":"oc"`) {
		t.Fatalf("expected provider param, got %q", w.Header().Get(errorParamsHeader))
	}
}

func TestRedeemInvalidOpenTokenSendsStructuredErrorCode(t *testing.T) {
	b, err := openBrowserSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.db.Close()
	w := httptest.NewRecorder()
	b.redeemOpenToken(w, httptest.NewRequest("GET", "/auth/open?token=short", nil))
	if w.Code != http.StatusUnauthorized || w.Header().Get(errorCodeHeader) != codeInvalidOpenToken {
		t.Fatalf("got status=%d code=%q", w.Code, w.Header().Get(errorCodeHeader))
	}
}
