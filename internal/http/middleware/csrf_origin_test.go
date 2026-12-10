package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequireSameOriginFormAllowsPrivateReferrerPolicy(t *testing.T) {
	handler := RequireSameOriginForm(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, test := range []struct {
		origin string
		site   string
		status int
	}{
		{"null", "same-origin", http.StatusNoContent},
		{"null", "", http.StatusForbidden},
		{"null", "cross-site", http.StatusForbidden},
		{"https://other.example.test", "same-origin", http.StatusForbidden},
		{"https://auth.example.test", "same-origin", http.StatusNoContent},
	} {
		req := httptest.NewRequest(http.MethodPost, "https://auth.example.test/auth/setup", nil)
		req.Header.Set("Origin", test.origin)
		req.Header.Set("Sec-Fetch-Site", test.site)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != test.status {
			t.Errorf("origin %q site %q: got %d, want %d", test.origin, test.site, rec.Code, test.status)
		}
	}
}
