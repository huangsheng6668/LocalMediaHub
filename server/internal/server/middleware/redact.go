package middleware

import (
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
)

// RedactQueryCredentials must be registered immediately after Echo's Logger.
// Logger reads RequestURI as the middlewares unwind. Wait until after the
// handler runs so both net/http and Echo see the original credentials.
func RedactQueryCredentials() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			req := c.Request()
			err := next(c)
			if raw := req.URL.RawQuery; raw != "" {
				if safe := redactQuery(raw); safe != raw {
					req.URL.RawQuery = safe
					req.RequestURI = req.URL.RequestURI()
				}
			}
			return err
		}
	}
}

// Only decode names. Preserve the order and escaping of unrelated fields,
// redact every occurrence (even a malformed value), and avoid allocating a
// query map or rebuilding the URI when no credentials are present.
func redactQuery(raw string) string {
	var out strings.Builder
	copied := 0
	for start := 0; start < len(raw); {
		field, _, _ := strings.Cut(raw[start:], "&")
		end := start + len(field)
		if key, _, ok := strings.Cut(field, "="); ok && credentialKey(key) {
			out.WriteString(raw[copied : start+len(key)+1])
			out.WriteString("REDACTED")
			copied = end
		}
		start = end + 1
	}
	if copied == 0 {
		return raw
	}
	out.WriteString(raw[copied:])
	return out.String()
}

func credentialKey(key string) bool {
	if strings.Contains(key, "%") {
		key, _ = url.QueryUnescape(key)
	}
	return key == "token" || key == "sig"
}
