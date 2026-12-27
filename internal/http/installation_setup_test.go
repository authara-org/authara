package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInstallationSetupGate(t *testing.T) {
	tests := []struct {
		name, state, method, path string
		want                      int
		htmx                      bool
	}{
		{"operator", "claimable", "GET", "/auth/operator", 303, false},
		{"login", "claimable", "GET", "/auth/login", 303, false},
		{"api", "claimable", "POST", "/auth/api/v1/signup/direct", 303, false},
		{"internal api", "claimable", "GET", "/auth/internal/v1/users/example", 303, false},
		{"htmx", "claimable", "POST", "/auth/login", 200, true},
		{"setup submit", "claimable", "POST", "/auth/setup", 204, false},
		{"setup page", "claimable", "GET", "/auth/setup", 204, false},
		{"styles", "claimable", "GET", "/auth/static/app.css", 204, false},
		{"readiness", "claimable", "GET", "/auth/ready", 204, false},
		{"issuer keys", "claimable", "GET", "/auth/.well-known/jwks.json", 204, false},
		{"other origin paths", "claimable", "GET", "/app/register", 204, false},
		{"sealed", "sealed", "GET", "/auth/operator", 204, false},
		{"fresh without setup key", "fresh", "POST", "/auth/api/v1/signup/direct", 303, false},
		{"unavailable state", "", "GET", "/auth/operator", 503, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := installationSetupGate(func(context.Context) (string, error) {
				if test.state == "" {
					return "", errors.New("state unavailable")
				}
				return test.state, nil
			})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(test.method, test.path, nil)
			if test.htmx {
				req.Header.Set("HX-Request", "true")
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != test.want {
				t.Fatalf("status = %d, want %d", res.Code, test.want)
			}
			if test.want == http.StatusSeeOther && res.Header().Get("Location") != installationSetupPath {
				t.Fatalf("location = %q", res.Header().Get("Location"))
			}
			if test.htmx && res.Header().Get("HX-Redirect") != installationSetupPath {
				t.Fatalf("HX-Redirect = %q", res.Header().Get("HX-Redirect"))
			}
		})
	}
}

func TestInstallationSetupGateCachesOnlySealed(t *testing.T) {
	state := "claimable"
	reads := 0
	handler := installationSetupGate(func(context.Context) (string, error) {
		reads++
		return state, nil
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	for _, current := range []string{"claimable", "claimable", "sealed", "sealed", "sealed"} {
		state = current
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/auth/operator", nil))
		want := http.StatusSeeOther
		if current == "sealed" {
			want = http.StatusNoContent
		}
		if res.Code != want {
			t.Fatalf("state %s: got %d, want %d", current, res.Code, want)
		}
	}
	if reads != 3 {
		t.Fatalf("read installation state %d times, want 3", reads)
	}
}
