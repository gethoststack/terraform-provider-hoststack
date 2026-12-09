package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New(srv.URL+"/", "hs_test_key", "terraform-provider-hoststack/test")
	c.minBackoff = time.Millisecond
	return c
}

func TestDoSendsAuthAndDecodes(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer hs_test_key" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "terraform-provider-hoststack/test" {
			t.Errorf("User-Agent = %q", got)
		}
		if r.URL.Path != "/api/projects/1" {
			t.Errorf("path = %q (base URL trailing slash must be trimmed)", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"name":"x"}` {
			t.Errorf("body = %s", body)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		_, _ = w.Write([]byte(`{"project":{"id":7}}`))
	})
	var out struct {
		Project struct {
			ID int64 `json:"id"`
		} `json:"project"`
	}
	if err := c.Do(context.Background(), "POST", "/api/projects/1", map[string]string{"name": "x"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.Project.ID != 7 {
		t.Fatalf("id = %d", out.Project.ID)
	}
}

func TestErrorShapes(t *testing.T) {
	cases := []struct {
		name, body, wantMsg, wantCode string
		status                        int
	}{
		{"string", `{"error":"Service not found"}`, "Service not found", "", 404},
		{"string with code", `{"error":"Pay first","code":"payment_required"}`, "Pay first", "payment_required", 402},
		{"object", `{"error":{"message":"Nope","code":"forbidden"}}`, "Nope", "forbidden", 403},
		{
			"zod",
			`{"success":false,"error":{"name":"ZodError","message":"[{\"path\":[\"type\"],\"message\":\"Invalid option\"},{\"path\":[\"links\",0,\"alias\"],\"message\":\"Too long\"}]"}}`,
			"invalid request — type: Invalid option; links.0.alias: Too long", "", 400,
		},
		{"not json", `<html>bad gateway</html>`, "<html>bad gateway</html>", "", 418},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			err := c.Do(context.Background(), "GET", "/x", nil, nil)
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("err = %v, want *APIError", err)
			}
			if apiErr.StatusCode != tc.status || apiErr.Message != tc.wantMsg || apiErr.Code != tc.wantCode {
				t.Fatalf("got %d %q %q", apiErr.StatusCode, apiErr.Message, apiErr.Code)
			}
			if IsNotFound(err) != (tc.status == 404) {
				t.Fatalf("IsNotFound = %v", IsNotFound(err))
			}
		})
	}
}

func TestRetriesTransientGet(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	if err := c.Do(context.Background(), "GET", "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestDoesNotRetryPostOn500(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	})
	err := c.Do(context.Background(), "POST", "/x", map[string]int{"a": 1}, nil)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 {
		t.Fatalf("want a 500 APIError, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("a POST that may have acted was retried: %d calls", calls.Load())
	}
}

func TestRetriesPostOn429(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})
	if err := c.Do(context.Background(), "POST", "/x", map[string]int{"a": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestGivesUpAfterMaxRetries(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	c.MaxRetries = 2
	err := c.Do(context.Background(), "GET", "/x", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 502 {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestContextCancelStopsRetrying(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	c.minBackoff = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := c.Do(ctx, "GET", "/x", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestEmptyBodyWithOut(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	var out struct{ A int }
	if err := c.Do(context.Background(), "DELETE", "/x", nil, &out); err != nil {
		t.Fatal(err)
	}
}
