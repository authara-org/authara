package redirect

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/authara-org/authara/internal/session/token"
)

func AudienceForPath(path string) token.Audience {
	if parsed, err := url.Parse(path); err == nil {
		path = parsed.Path
	}

	if pathIsWithin(path, "/admin") || pathIsWithin(path, "/auth/admin") {
		return token.AudienceAdmin
	}
	if pathIsWithin(path, "/operator") || pathIsWithin(path, "/auth/operator") {
		return token.AudienceOperator
	}
	return token.AudienceApp
}

func pathIsWithin(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func AudienceFromRequest(r *http.Request) (token.Audience, error) {
	raw := r.URL.Query().Get("audience")
	if raw == "" {
		return token.AudienceApp, nil
	}

	switch raw {
	case "app":
		return token.AudienceApp, nil
	case "admin":
		return token.AudienceAdmin, nil
	case "operator":
		return token.AudienceOperator, nil
	default:
		return "", errors.New("invalid audience")
	}
}

// ManagementAudience selects only native Authara console destinations.
func ManagementAudience(target string) (token.Audience, bool) {
	if !IsSafeReturnTo(target) {
		return "", false
	}
	u, err := url.Parse(target)
	if err != nil || u.Host != "" || u.Fragment != "" {
		return "", false
	}
	clean := path.Clean(u.Path)
	if clean != strings.TrimSuffix(u.Path, "/") {
		return "", false
	}
	switch {
	case pathIsWithin(clean, "/auth/admin"):
		return token.AudienceAdmin, true
	case pathIsWithin(clean, "/auth/operator"):
		return token.AudienceOperator, true
	default:
		return "", false
	}
}

// ManagementRecoveryAudience reads the console selected by the reset return.
func ManagementRecoveryAudience(target string) (token.Audience, bool) {
	u, err := url.Parse(target)
	if err != nil || !IsSafeReturnTo(target) || u.Path != "/auth/login" {
		return "", false
	}
	return ManagementAudience(u.Query().Get(ReturnToQueryParam))
}

// StaffRecovery is the native recovery return from the staff acceptance page.
func StaffRecovery(target string) bool {
	return target == "/auth/staff/accept?ready=1"
}
