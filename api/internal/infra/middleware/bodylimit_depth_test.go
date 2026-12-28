package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/pkg/handler"
)

func depthRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(BodyLimit(1 << 20))
	r.POST("/echo", func(c *gin.Context) {
		var body map[string]any
		if !handler.BindJSON(c, &body) {
			return
		}
		c.Status(http.StatusNoContent)
	})
	return r
}

func postBody(r *gin.Engine, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestBodyLimitRejectsDeeplyNestedJSON(t *testing.T) {
	r := depthRouter()
	deep := `{"a":` + strings.Repeat("[", handler.DefaultMaxJSONDepth) + strings.Repeat("]", handler.DefaultMaxJSONDepth) + `}`

	if w := postBody(r, "", deep); w.Code != http.StatusBadRequest {
		t.Fatalf("no Content-Type: status = %d, want 400; body %s", w.Code, w.Body.String())
	}
	w := postBody(r, "application/json; charset=utf-8", deep)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "COMMON.INVALID_INPUT") {
		t.Fatalf("body should carry COMMON.INVALID_INPUT: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "nested too deeply") {
		t.Fatalf("body should name the cause: %s", w.Body.String())
	}
}

func TestBodyLimitAcceptsOrdinaryJSON(t *testing.T) {
	r := depthRouter()
	ok := `{"a":{"b":[{"c":[1,2,{"d":"[[[[{{{{"}]}]}}`
	for _, contentType := range []string{"application/json", "application/merge-patch+json"} {
		if w := postBody(r, contentType, ok); w.Code != http.StatusNoContent {
			t.Fatalf("%s: status = %d, want 204; body %s", contentType, w.Code, w.Body.String())
		}
	}
}

func TestIsJSONBody(t *testing.T) {
	cases := map[string]bool{
		"application/json":                true,
		"application/json; charset=utf-8": true,
		"application/problem+json":        true,
		"multipart/form-data; boundary=x": false,
		"text/plain":                      false,
		"":                                true,
		"application/octet-stream":        false,
	}
	for contentType, want := range cases {
		req := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
		req.Header.Set("Content-Type", contentType)
		if got := isJSONBody(req); got != want {
			t.Errorf("isJSONBody(%q) = %v, want %v", contentType, got, want)
		}
	}
}
