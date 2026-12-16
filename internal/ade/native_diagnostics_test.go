package ade

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestNativeDiagnosticsKeepPrivateRequestAndResponseValuesOut(t *testing.T) {
	const querySentinel = "test-private-directory"
	const bodySentinel = "test-private-model-response"
	const credentialSentinel = "test-private-native-credential"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, password, ok := r.BasicAuth(); !ok || password != credentialSentinel {
			t.Error("fixture transport lost its auth header")
		}
		http.Error(w, bodySentinel, http.StatusTeapot)
	}))
	defer server.Close()
	p := &Provider{address: server.URL, client: server.Client(), password: credentialSentinel}
	path := "/api/session?location=" + url.QueryEscape(querySentinel)
	var logfile bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logfile)
	t.Cleanup(func() { log.SetOutput(writer) })
	assertPrivate := func(err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected a Native request failure")
		}
		recorder := httptest.NewRecorder()
		nativeError(recorder, err)
		if recorder.Code != http.StatusBadGateway {
			t.Fatal("browser received an incorrect provider failure status")
		}
		for _, private := range []string{querySentinel, bodySentinel, credentialSentinel} {
			if strings.Contains(err.Error(), private) || strings.Contains(logfile.String(), private) ||
				strings.Contains(recorder.Body.String(), private) {
				t.Error("Native diagnostic retained a private test sentinel")
			}
		}
	}
	_, err := p.call(context.Background(), http.MethodGet, path, nil)
	assertPrivate(err)
	if nativeStatus(err) != 418 {
		t.Fatal("Native HTTP status unavailable for recovery")
	}
	server.Close()
	_, err = p.call(context.Background(), http.MethodGet, path, nil)
	assertPrivate(err)
	if err == nil || !strings.Contains(err.Error(), "/api/session") {
		t.Fatal("Native transport diagnostic lost its endpoint")
	}
}
