package handler

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/pkg/pagination"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

type parityItem struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type parityService struct{}

var errParityStorage = errors.New("dial tcp 10.0.0.1:5432: connection refused")

func (parityService) get(id uint) (*parityItem, error) {
	switch id {
	case 404:
		return nil, fmt.Errorf("load item %d: %w", id, response.ErrNotFound)
	case 409:
		return nil, fmt.Errorf("item %d: %w", id, response.ErrConflict)
	case 500:
		return nil, errParityStorage
	}
	return &parityItem{ID: id, Name: "item"}, nil
}

func (parityService) list() ([]*parityItem, int64) {
	return []*parityItem{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}}, 42
}

func parityFieldErrors(request *bindingProbe) map[string][]string {
	if request.Username == "reserved" {
		return map[string][]string{"username": {"is reserved"}}
	}
	return nil
}

// registerOldStyle is the reference: guard helpers that write, then response.* calls.
func registerOldStyle(group *gin.RouterGroup) {
	service := parityService{}
	group.GET("/items", func(c *gin.Context) {
		if _, ok := GetUserID(c); !ok {
			return
		}
		var query bindingQueryProbe
		if !BindQuery(c, &query) {
			return
		}
		page := pagination.FromContext(c)
		items, total := service.list()
		paginator := pagination.NewPaginator(items, total, page.GetPage(), page.GetPerPage())
		paginator.SetPath(c.Request.URL.Path)
		response.Success(c, paginator)
	})
	group.GET("/items/:id", func(c *gin.Context) {
		if _, ok := GetUserID(c); !ok {
			return
		}
		id, ok := ParseID(c, "id")
		if !ok {
			return
		}
		item, err := service.get(id)
		if err != nil {
			response.HandleError(c, "Failed to get item", err)
			return
		}
		response.Success(c, item)
	})
	group.POST("/items", func(c *gin.Context) {
		if _, ok := GetUserID(c); !ok {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64)
		var request bindingProbe
		if !BindJSON(c, &request) {
			return
		}
		if fields := parityFieldErrors(&request); len(fields) > 0 {
			response.ValidationFailed(c, fields)
			return
		}
		response.Created(c, &parityItem{ID: 7, Name: request.Username})
	})
	group.DELETE("/items/:id", func(c *gin.Context) {
		id, ok := ParseID(c, "id")
		if !ok {
			return
		}
		if _, err := service.get(id); err != nil {
			response.HandleError(c, "Failed to delete item", err)
			return
		}
		response.NoContent(c)
	})
	group.POST("/jobs", func(c *gin.Context) {
		response.Accepted(c, &parityItem{ID: 9, Name: "queued"})
	})
	group.GET("/forbidden", func(c *gin.Context) {
		response.ErrorWithDetails(c, http.StatusForbidden, "Feature disabled", nil)
	})
}

// registerNewStyle is the same API written as result-returning handlers.
func registerNewStyle(group *gin.RouterGroup) {
	service := parityService{}
	group.GET("/items", Wrap(func(c *gin.Context) (any, error) {
		if _, err := UserID(c); err != nil {
			return nil, err
		}
		var query bindingQueryProbe
		if err := DecodeQuery(c, &query); err != nil {
			return nil, err
		}
		page := pagination.FromContext(c)
		items, total := service.list()
		paginator := pagination.NewPaginator(items, total, page.GetPage(), page.GetPerPage())
		paginator.SetPath(c.Request.URL.Path)
		return paginator, nil
	}))
	group.GET("/items/:id", Wrap(func(c *gin.Context) (any, error) {
		if _, err := UserID(c); err != nil {
			return nil, err
		}
		id, err := PathID(c, "id")
		if err != nil {
			return nil, err
		}
		item, err := service.get(id)
		return item, Fail("Failed to get item", err)
	}))
	group.POST("/items", Wrap(func(c *gin.Context) (any, error) {
		if _, err := UserID(c); err != nil {
			return nil, err
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64)
		var request bindingProbe
		if err := DecodeJSON(c, &request); err != nil {
			return nil, err
		}
		if err := Invalid(parityFieldErrors(&request)); err != nil {
			return nil, err
		}
		return Created(&parityItem{ID: 7, Name: request.Username}), nil
	}))
	group.DELETE("/items/:id", Wrap(func(c *gin.Context) (any, error) {
		id, err := PathID(c, "id")
		if err != nil {
			return nil, err
		}
		_, err = service.get(id)
		return NoContent(), Fail("Failed to delete item", err)
	}))
	group.POST("/jobs", Wrap(func(c *gin.Context) (any, error) {
		return Accepted(&parityItem{ID: 9, Name: "queued"}), nil
	}))
	group.GET("/forbidden", Wrap(func(c *gin.Context) (any, error) {
		return nil, StatusError(http.StatusForbidden, "Feature disabled", nil)
	}))
}

func parityEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	context := func(c *gin.Context) {
		c.Set("request_id", "req-parity-1")
		switch c.GetHeader("X-Test-User") {
		case "":
		case "wrong-type":
			c.Set("userID", "not-a-number")
		default:
			c.Set("userID", uint(11))
		}
	}
	registerOldStyle(engine.Group("/old", context))
	registerNewStyle(engine.Group("/new", context))
	return engine
}

func parityRequest(engine *gin.Engine, prefix, method, path, body, user string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, prefix+path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		request.Header.Set("X-Test-User", user)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

// TestWrapMatchesWritingHandlers proves a result-returning handler answers with the same status,
// headers and body bytes as the equivalent handler that writes its response.
func TestWrapMatchesWritingHandlers(t *testing.T) {
	const user = "member"
	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		user       string
		wantStatus int
		wantCode   string
	}{
		{name: "success", method: http.MethodGet, path: "/items/5", user: user, wantStatus: 200},
		{name: "paginated list", method: http.MethodGet, path: "/items?page=2&per_page=2", user: user, wantStatus: 200},
		{name: "created", method: http.MethodPost, path: "/items", body: `{"username":"alice"}`, user: user, wantStatus: 201},
		{name: "no content", method: http.MethodDelete, path: "/items/5", user: user, wantStatus: 204},
		{name: "accepted", method: http.MethodPost, path: "/jobs", user: user, wantStatus: 202},
		{
			name: "validation failure", method: http.MethodPost, path: "/items",
			body: `{"username":"a@b","role":"owner"}`, user: user,
			wantStatus: 422, wantCode: "COMMON.VALIDATION_FAILED",
		},
		{
			name: "hand-written validation failure", method: http.MethodPost, path: "/items",
			body: `{"username":"reserved"}`, user: user,
			wantStatus: 422, wantCode: "COMMON.VALIDATION_FAILED",
		},
		{
			name: "oversized body", method: http.MethodPost, path: "/items",
			body: `{"username":"` + strings.Repeat("a", 80) + `"}`, user: user,
			wantStatus: 413, wantCode: "COMMON.REQUEST_TOO_LARGE",
		},
		{
			name: "malformed json", method: http.MethodPost, path: "/items",
			body: `{"username":`, user: user,
			wantStatus: 400, wantCode: "COMMON.INVALID_INPUT",
		},
		{
			name: "invalid query", method: http.MethodGet, path: "/items?status=exploded", user: user,
			wantStatus: 400, wantCode: "COMMON.INVALID_INPUT",
		},
		{
			name: "non-numeric id", method: http.MethodGet, path: "/items/abc", user: user,
			wantStatus: 400, wantCode: "COMMON.INVALID_INPUT",
		},
		{
			name: "zero id", method: http.MethodGet, path: "/items/0", user: user,
			wantStatus: 400, wantCode: "COMMON.INVALID_INPUT",
		},
		{
			name: "not found", method: http.MethodGet, path: "/items/404", user: user,
			wantStatus: 404, wantCode: "COMMON.NOT_FOUND",
		},
		{
			name: "mapped conflict", method: http.MethodGet, path: "/items/409", user: user,
			wantStatus: 409, wantCode: "COMMON.CONFLICT",
		},
		{
			name: "not found on delete", method: http.MethodDelete, path: "/items/404", user: user,
			wantStatus: 404, wantCode: "COMMON.NOT_FOUND",
		},
		{
			name: "unauthorized", method: http.MethodGet, path: "/items/5",
			wantStatus: 401, wantCode: "AUTH.UNAUTHORIZED",
		},
		{
			name: "unauthorized before body", method: http.MethodPost, path: "/items", body: `{"username":`,
			wantStatus: 401, wantCode: "AUTH.UNAUTHORIZED",
		},
		{
			name: "invalid user id type", method: http.MethodGet, path: "/items/5", user: "wrong-type",
			wantStatus: 500, wantCode: "COMMON.INTERNAL",
		},
		{
			name: "unmapped internal error", method: http.MethodGet, path: "/items/500", user: user,
			wantStatus: 500, wantCode: "COMMON.INTERNAL",
		},
		{
			name: "explicit status", method: http.MethodGet, path: "/forbidden", user: user,
			wantStatus: 403, wantCode: "AUTH.FORBIDDEN",
		},
	}

	engine := parityEngine()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			old := parityRequest(engine, "/old", tc.method, tc.path, tc.body, tc.user)
			current := parityRequest(engine, "/new", tc.method, tc.path, tc.body, tc.user)

			require.Equal(t, tc.wantStatus, old.Code, "reference handler status")
			if tc.wantCode != "" {
				require.Contains(t, old.Body.String(), `"error_code":"`+tc.wantCode+`"`)
				require.Contains(t, old.Body.String(), `"request_id":"req-parity-1"`)
			}
			assert.Equal(t, old.Code, current.Code)
			assert.Equal(t, old.Header(), current.Header())
			// The only allowed difference is the route prefix inside pagination links.
			assert.Equal(t,
				old.Body.String(),
				strings.ReplaceAll(current.Body.String(), `/new/`, `/old/`),
			)
		})
	}
}

func TestWrapIgnoresTheResultWhenAnErrorIsReturned(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/items", Wrap(func(c *gin.Context) (any, error) {
		return &parityItem{ID: 1, Name: "leaked"}, Fail("Failed to get item", response.ErrNotFound)
	}))
	recorder := send(engine, http.MethodGet, "/items", "")
	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.NotContains(t, recorder.Body.String(), "leaked")
}

func TestWrapLeavesAnAlreadyWrittenResponseAlone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/redirect", Wrap(func(c *gin.Context) (any, error) {
		c.Redirect(http.StatusFound, "/elsewhere")
		return nil, nil
	}))
	engine.GET("/stream", Wrap(func(c *gin.Context) (any, error) {
		c.String(http.StatusOK, "partial")
		return nil, errParityStorage
	}))

	redirect := send(engine, http.MethodGet, "/redirect", "")
	assert.Equal(t, http.StatusFound, redirect.Code)
	assert.Equal(t, "/elsewhere", redirect.Header().Get("Location"))

	stream := send(engine, http.MethodGet, "/stream", "")
	assert.Equal(t, http.StatusOK, stream.Code)
	assert.Equal(t, "partial", stream.Body.String())
}

func TestWrapWritesTheSuccessEnvelopeForANilResult(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/nothing", Wrap(func(c *gin.Context) (any, error) { return nil, nil }))
	recorder := send(engine, http.MethodGet, "/nothing", "")
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"code":0,"message":"success"}`, recorder.Body.String())
}

func TestFailAndInvalidPassNilThrough(t *testing.T) {
	assert.NoError(t, Fail("Failed to get item", nil))
	assert.NoError(t, Invalid(nil))
	assert.NoError(t, Invalid(map[string][]string{}))

	wrapped := Fail("Failed to get item", fmt.Errorf("load: %w", response.ErrNotFound))
	assert.ErrorIs(t, wrapped, response.ErrNotFound)
}

func TestWriteErrorUsesTheStatusTextWithoutAFailMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/items", Wrap(func(c *gin.Context) (any, error) {
		return nil, fmt.Errorf("load: %w", response.ErrNotFound)
	}))
	recorder := send(engine, http.MethodGet, "/items", "")
	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"message":"Not Found"`)
	assert.Contains(t, recorder.Body.String(), `"error_code":"COMMON.NOT_FOUND"`)
}

// A helper error keeps its own response even when a handler annotates it by mistake.
func TestWriteErrorPrefersHelperErrorsOverFailMessages(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/items/:id", Wrap(func(c *gin.Context) (any, error) {
		_, err := PathID(c, "id")
		return nil, Fail("Failed to get item", err)
	}))
	recorder := send(engine, http.MethodGet, "/items/abc", "")
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"message":"Invalid ID format"`)
}
