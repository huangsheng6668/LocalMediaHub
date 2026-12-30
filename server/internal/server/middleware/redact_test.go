package middleware

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	echoMw "github.com/labstack/echo/v4/middleware"
	"github.com/stretchr/testify/require"
)

func TestRedactQueryCredentials(t *testing.T) {
	const path = "/media/part%2Fone%3Fclip.mp4"
	for _, tc := range []struct{ query, logged string }{
		{"token=secret&other=keep", "token=REDACTED&other=keep"},
		{"sig=secret&key=%2fA+B", "sig=REDACTED&key=%2fA+B"},
		{"token=&token=second&sig=x&sig=last", "token=REDACTED&token=REDACTED&sig=REDACTED&sig=REDACTED"},
		{"%74oken=a+b&s%69g=secret", "%74oken=REDACTED&s%69g=REDACTED"},
		{"other=keep&sig=%ZZ", "other=keep&sig=REDACTED"},
		{"path=%2FA%2FB&signature=5&notoken=1", "path=%2FA%2FB&signature=5&notoken=1"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			var logs bytes.Buffer
			e := echo.New()
			e.Logger.SetOutput(&logs)
			e.Use(echoMw.Logger(), RedactQueryCredentials())
			uri := path + "?" + tc.query
			req := httptest.NewRequest(http.MethodGet, uri, nil)
			params := req.URL.Query()
			e.GET("/media/*", func(c echo.Context) error {
				require.Equal(t, uri, c.Request().RequestURI)
				require.Equal(t, tc.query, c.Request().URL.RawQuery)
				require.Equal(t, params, c.QueryParams())
				require.Equal(t, params, c.Request().URL.Query())
				return c.NoContent(http.StatusOK)
			})
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tc.logged, req.URL.RawQuery)
			require.Equal(t, path+"?"+tc.logged, req.RequestURI)
			var entry struct{ URI string }
			require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
			require.Equal(t, req.RequestURI, entry.URI)
		})
	}
}
