package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// pollInterval is how often waitUntil asks again. A variable so unit tests
// against a fake API do not have to sleep.
var pollInterval = 3 * time.Second

// waitUntil calls check until it reports done, returns an error, the context
// ends or timeout passes. what names the condition in the timeout error.
func waitUntil(ctx context.Context, timeout time.Duration, what string, check func(context.Context) (bool, error)) error {
	deadline := time.Now().Add(timeout)
	for {
		done, err := check(ctx)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %s waiting for %s", timeout, what)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s: %w", what, ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

// stringSetOrNull is stringSet, but null for an empty list — for optional set
// attributes where the API answers "nothing" with [] (or null) and the
// configuration said nothing at all.
func stringSetOrNull(vals []string) types.Set {
	if len(vals) == 0 {
		return types.SetNull(types.StringType)
	}
	return stringSet(vals)
}

// oneOfList renders a list of values for a MarkdownDescription: `a`, `b`, `c`.
func oneOfList(vals []string) string {
	quoted := make([]string, 0, len(vals))
	for _, v := range vals {
		quoted = append(quoted, "`"+v+"`")
	}
	return strings.Join(quoted, ", ")
}

// notFound is a 404 for an object found missing from a list answer, so
// readFailed drops it from state like any other 404.
func notFound(what string) error {
	return &client.APIError{StatusCode: http.StatusNotFound, Method: "GET", Message: what + " not found"}
}
