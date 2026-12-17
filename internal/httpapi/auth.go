package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	authRoleContextKey = "httpapi.authRole"
	authRoleWrite      = "write"
	authRoleRead       = "read"
)

// WithAuthToken protects every /api/v1 route with a static bearer token that
// has full read-write access. Requests without a well-formed
// "Authorization: Bearer <token>" header, or with a different token, get
// HTTP 401 before any handler runs, so they have no side effects. /health
// stays public.
//
// Without this option the /api/v1 routes are not authenticated: the
// coordinator only omits it in explicit loopback development mode.
func WithAuthToken(token string) Option {
	return func(a *API) {
		a.authToken = []byte(token)
	}
}

// WithReadToken adds a distinct read-only bearer credential. It only allows
// GET and HEAD requests; any other method is rejected with HTTP 403 before
// the handler runs. The read-only credential never grants write access.
func WithReadToken(token string) Option {
	return func(a *API) {
		a.readToken = []byte(token)
	}
}

// WithReadOnlyToken is an alias for WithReadToken.
func WithReadOnlyToken(token string) Option {
	return WithReadToken(token)
}

// requireBearerToken keeps the original write-only middleware signature.
func requireBearerToken(token []byte) gin.HandlerFunc {
	return requireBearerTokens(token, nil)
}

// requireBearerTokens rejects requests whose bearer token matches neither the
// write token nor the read token. The read token is additionally limited to
// GET and HEAD methods. Tokens and the Authorization header are never logged.
func requireBearerTokens(writeToken, readToken []byte) gin.HandlerFunc {
	return func(c *gin.Context) {
		presented, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			abortUnauthorized(c)
			return
		}

		presentedBytes := []byte(presented)
		writeMatch := len(writeToken) > 0 &&
			subtle.ConstantTimeCompare(presentedBytes, writeToken) == 1
		readMatch := len(readToken) > 0 &&
			subtle.ConstantTimeCompare(presentedBytes, readToken) == 1
		if !writeMatch && !readMatch {
			abortUnauthorized(c)
			return
		}

		if writeMatch {
			c.Set(authRoleContextKey, authRoleWrite)
			c.Next()
			return
		}

		switch c.Request.Method {
		case http.MethodGet, http.MethodHead:
		default:
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "forbidden",
			})
			return
		}

		c.Set(authRoleContextKey, authRoleRead)
		c.Next()
	}
}

func abortUnauthorized(c *gin.Context) {
	c.Header("WWW-Authenticate", `Bearer realm="trasgo"`)
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
		"error": "unauthorized",
	})
}

// isReadOnlyRequest reports whether the request was authenticated with the
// read-only credential. Responses use a safe projection in that case.
func isReadOnlyRequest(c *gin.Context) bool {
	role, ok := c.Get(authRoleContextKey)
	return ok && role == authRoleRead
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
