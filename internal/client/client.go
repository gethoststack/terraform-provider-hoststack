// Package client is a small HTTP client for the HostStack REST API, shaped for
// a Terraform provider: every call takes a context, transient failures are
// retried, and errors keep the HTTP status so a 404 can drop a resource from
// state instead of failing the plan.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultEndpoint is the production API.
const DefaultEndpoint = "https://hoststack.dev"

// Client talks to one HostStack API with one API key.
type Client struct {
	BaseURL    string
	apiKey     string
	userAgent  string
	HTTP       *http.Client
	MaxRetries int
	// minBackoff is the first retry delay; it doubles per attempt (with jitter).
	minBackoff time.Duration
}

// New returns a client for baseURL. userAgent should name the provider version.
func New(baseURL, apiKey, userAgent string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		userAgent:  userAgent,
		HTTP:       &http.Client{Timeout: 120 * time.Second},
		MaxRetries: 4,
		minBackoff: 500 * time.Millisecond,
	}
}

// APIError is a non-2xx answer from the API.
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	// Message is the API's own explanation, when it gave one.
	Message string
	// Code is the API's machine-readable error code, when it gave one.
	Code string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	if e.Code != "" {
		return fmt.Sprintf("HostStack API %s %s returned %d (%s): %s", e.Method, e.Path, e.StatusCode, e.Code, msg)
	}
	return fmt.Sprintf("HostStack API %s %s returned %d: %s", e.Method, e.Path, e.StatusCode, msg)
}

// IsNotFound reports whether err is the API saying the object does not exist.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// Do sends a request and decodes a JSON answer into out (when out is non-nil).
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding request body: %w", err)
		}
	}

	for attempt := 0; ; attempt++ {
		respBody, err := c.once(ctx, method, path, payload)
		if err == nil {
			if out == nil || len(bytes.TrimSpace(respBody)) == 0 {
				return nil
			}
			if err := json.Unmarshal(respBody, out); err != nil {
				return fmt.Errorf("decoding answer from %s %s: %w", method, path, err)
			}
			return nil
		}
		wait, retry := c.retryAfter(err, method, attempt)
		if !retry {
			var r *retryableAPIError
			if errors.As(err, &r) {
				return r.APIError
			}
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(wait):
		}
	}
}

type transportError struct{ err error }

func (e *transportError) Error() string { return e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

type retryableAPIError struct {
	*APIError
	retryAfter time.Duration
}

func (e *retryableAPIError) Unwrap() error { return e.APIError }

func (c *Client) once(ctx context.Context, method, path string, payload []byte) ([]byte, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, &transportError{err: fmt.Errorf("%s %s: %w", method, path, err)}
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, &transportError{err: fmt.Errorf("reading answer from %s %s: %w", method, path, err)}
	}
	if resp.StatusCode < 300 {
		return respBody, nil
	}

	apiErr := &APIError{StatusCode: resp.StatusCode, Method: method, Path: path}
	apiErr.Message, apiErr.Code = parseErrorBody(respBody)
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, &retryableAPIError{APIError: apiErr, retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	return nil, apiErr
}

// retryAfter decides whether a failed attempt is worth repeating. Writes are
// only retried when the request never reached a handler that could have acted
// on it (429, 502/503/504) — a 500 on a POST may already have created the row.
func (c *Client) retryAfter(err error, method string, attempt int) (time.Duration, bool) {
	if attempt >= c.MaxRetries {
		return 0, false
	}
	backoff := c.minBackoff << attempt
	backoff += time.Duration(rand.Int64N(int64(backoff/2) + 1))

	var r *retryableAPIError
	if errors.As(err, &r) {
		idempotent := method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
		switch r.StatusCode {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		default:
			if !idempotent {
				return 0, false
			}
		}
		if r.retryAfter > 0 {
			backoff = min(r.retryAfter, 60*time.Second)
		}
		return backoff, true
	}
	var t *transportError
	if errors.As(err, &t) && method == http.MethodGet {
		return backoff, true
	}
	return 0, false
}

func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}

// parseErrorBody understands the API's error shapes:
//
//	{"error": "message", "code": "…"}
//	{"error": {"message": "…", "code": "…"}}
//	{"success": false, "error": {"name": "ZodError", "message": "[{…issues…}]"}}
func parseErrorBody(body []byte) (message, code string) {
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Code    string          `json:"code"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		text := strings.TrimSpace(string(body))
		if len(text) > 500 {
			text = text[:500] + "…"
		}
		return text, ""
	}
	code = envelope.Code
	var s string
	if json.Unmarshal(envelope.Error, &s) == nil && s != "" {
		return s, code
	}
	var obj struct {
		Name    string `json:"name"`
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(envelope.Error, &obj) == nil && (obj.Message != "" || obj.Code != "") {
		if obj.Code != "" {
			code = obj.Code
		}
		if obj.Name == "ZodError" {
			return formatZodIssues(obj.Message), code
		}
		return obj.Message, code
	}
	if envelope.Message != "" {
		return envelope.Message, code
	}
	return strings.TrimSpace(string(body)), code
}

// formatZodIssues turns a serialized list of validation issues into
// "field: message; field: message", using the API's field names.
func formatZodIssues(raw string) string {
	var issues []struct {
		Path    []any  `json:"path"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(raw), &issues) != nil || len(issues) == 0 {
		return raw
	}
	parts := make([]string, 0, len(issues))
	for _, is := range issues {
		segs := make([]string, 0, len(is.Path))
		for _, p := range is.Path {
			segs = append(segs, fmt.Sprint(p))
		}
		if len(segs) == 0 {
			parts = append(parts, is.Message)
			continue
		}
		parts = append(parts, strings.Join(segs, ".")+": "+is.Message)
	}
	return "invalid request — " + strings.Join(parts, "; ")
}

// PathEscape escapes one path segment.
func PathEscape(s string) string { return url.PathEscape(s) }
