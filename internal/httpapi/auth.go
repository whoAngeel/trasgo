package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// WithAuthToken protects every /api/v1 route with a static bearer token.
// Requests without a well-formed "Authorization: Bearer <token>" header, or
// with a different token, get HTTP 401 before any handler runs, so they have
// no side effects. /health stays public.
//
// Without this option the /api/v1 routes are not authenticated: the
// coordinator only omits it in explicit loopback development mode.
func WithAuthToken(token string) Option {
	return func(a *API) {
		a.authToken = []byte(token)
	}
}

// requireBearerToken rejects requests whose bearer token does not match.
// The token and the Authorization header are never logged.
func requireBearerToken(token []byte) gin.HandlerFunc {
	return func(c *gin.Context) {
		presented, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok || subtle.ConstantTimeCompare([]byte(presented), token) != 1 {
			c.Header("WWW-Authenticate", `Bearer realm="trasgo"`)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "unauthorized",
			})
			return
		}
		c.Next()
	}
}

// bearerToken extracts the credentials of a "Bearer <token>" header. The
// scheme is case-insensitive (RFC 7235); exactly one space separates it from
// a non-empty token without whitespace.
func bearerToken(header string) (string, bool) {
	scheme, credentials, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	if credentials == "" || strings.ContainsAny(credentials, " \t\r\n") {
		return "", false
	}
	return credentials, true
}
