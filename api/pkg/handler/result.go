package handler

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/pkg/response"
)

// Func is a handler that returns its outcome instead of writing it. Wrap turns it into a Gin
// handler, so a forgotten "return" after an error can no longer fall through to a second write.
//
//	func (h *Handler) Get(c *gin.Context) (any, error) {
//	    id, err := handler.PathID(c, "id")
//	    if err != nil {
//	        return nil, err
//	    }
//	    item, err := h.service.Get(c.Request.Context(), id)
//	    return item, handler.Fail("Item not found", err)
//	}
//
//	auth.GET("/items/:id", handler.Wrap(h.Get))
type Func func(c *gin.Context) (any, error)

// Wrap adapts a Func to Gin. A returned error is written by WriteError and the result is ignored.
// Otherwise the result is written as the shared success envelope: Created, Accepted and NoContent
// select their status, and any other value, including a paginator, goes through response.Success.
// A Func that already wrote the response itself (a redirect, a stream, a cursor page) returns
// nil, nil and Wrap writes nothing more.
func Wrap(fn Func) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := fn(c)
		if c.Writer.Written() {
			return
		}
		if err != nil {
			WriteError(c, err)
			return
		}
		if outcome, ok := result.(Result); ok {
			outcome.write(c)
			return
		}
		response.Success(c, result)
	}
}

// Result is a success outcome with a status other than 200.
type Result struct {
	write func(c *gin.Context)
}

// Created answers 201 with data, as response.Created does.
func Created(data any) Result {
	return Result{write: func(c *gin.Context) { response.Created(c, data) }}
}

// Accepted answers 202 with data, as response.Accepted does.
func Accepted(data any) Result {
	return Result{write: func(c *gin.Context) { response.Accepted(c, data) }}
}

// NoContent answers 204 without a body, as response.NoContent does.
func NoContent() Result {
	return Result{write: response.NoContent}
}

// Fail attaches the client-facing message to a service error, and returns nil when err is nil so a
// handler can end with "return result, handler.Fail(message, err)". Status and error_code still
// come from the central error mapping, exactly as response.HandleError(c, message, err).
func Fail(message string, err error) error {
	if err == nil {
		return nil
	}
	return &failure{message: message, cause: err}
}

// StatusError is a failure with an explicit status, written as response.ErrorWithDetails writes
// it. Prefer a mapped sentinel error and Fail; use this for transport-level rejections only.
func StatusError(statusCode int, message string, cause error) error {
	return &responseError{
		message: message,
		cause:   cause,
		write:   func(c *gin.Context) { response.ErrorWithDetails(c, statusCode, message, cause) },
	}
}

// Invalid is a 422 COMMON.VALIDATION_FAILED failure carrying per-field messages. It returns nil
// when there are none, so hand-written validation can be passed straight through.
func Invalid(fields map[string][]string) error {
	if len(fields) == 0 {
		return nil
	}
	return &responseError{
		message: "Validation failed",
		write:   func(c *gin.Context) { response.ValidationFailed(c, fields) },
	}
}

// WriteError writes the response for an error returned by a Func. Errors from this package's
// helpers keep their own status; every other error is resolved by the central error mapping. An
// error without a Fail message is written with the status text as its message.
func WriteError(c *gin.Context, err error) {
	var direct *responseError
	if errors.As(err, &direct) {
		direct.write(c)
		return
	}
	var annotated *failure
	if errors.As(err, &annotated) {
		response.HandleError(c, annotated.message, annotated.cause)
		return
	}
	response.HandleError(c, http.StatusText(response.DefaultErrorMapper.GetStatusCode(err)), err)
}

// UserID returns the authenticated user ID, or the 401 that GetUserID writes.
func UserID(c *gin.Context) (uint, error) {
	value, exists := c.Get("userID")
	if !exists {
		return 0, &responseError{
			message: "Unauthorized",
			write:   func(c *gin.Context) { response.Unauthorized(c) },
		}
	}
	switch v := value.(type) {
	case uint:
		return v, nil
	case int:
		return uint(v), nil
	case int64:
		return uint(v), nil
	case uint64:
		return uint(v), nil
	case float64:
		return uint(v), nil
	default:
		return 0, StatusError(http.StatusInternalServerError, "Invalid user ID type", nil)
	}
}

// PathID returns a positive numeric path parameter, or the 400 that ParseID writes.
func PathID(c *gin.Context, param string) (uint, error) {
	id, err := strconv.ParseUint(c.Param(param), 10, 64)
	if err != nil || id == 0 {
		return 0, StatusError(http.StatusBadRequest, "Invalid ID format", err)
	}
	return uint(id), nil
}

// DecodeJSON binds and validates a JSON body. Its error is written as BindJSON writes it: 422 for
// field validation, 413 for an oversized body, and 400 for malformed JSON.
func DecodeJSON(c *gin.Context, obj any) error {
	useWireFieldNames()
	if err := c.ShouldBindJSON(obj); err != nil {
		return &responseError{
			message: "Invalid request body",
			cause:   err,
			write:   func(c *gin.Context) { WriteBodyError(c, err) },
		}
	}
	return nil
}

// DecodeQuery binds and validates query parameters, or returns the 400 that BindQuery writes.
func DecodeQuery(c *gin.Context, obj any) error {
	useWireFieldNames()
	if err := c.ShouldBindQuery(obj); err != nil {
		return StatusError(http.StatusBadRequest, "Invalid query parameters", err)
	}
	return nil
}

// DecodeURI binds and validates URI parameters, or returns the 400 that BindURI writes.
func DecodeURI(c *gin.Context, obj any) error {
	if err := c.ShouldBindUri(obj); err != nil {
		return StatusError(http.StatusBadRequest, "Invalid URI parameters", err)
	}
	return nil
}

// failure is a service error annotated with the message the client sees.
type failure struct {
	message string
	cause   error
}

func (e *failure) Error() string { return e.message + ": " + e.cause.Error() }
func (e *failure) Unwrap() error { return e.cause }

// responseError is a failure that already knows the exact response to write.
type responseError struct {
	message string
	cause   error
	write   func(c *gin.Context)
}

func (e *responseError) Error() string {
	if e.cause == nil {
		return e.message
	}
	return e.message + ": " + e.cause.Error()
}

func (e *responseError) Unwrap() error { return e.cause }
