package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
)

func TestCreateVolumeWhenPathFree(t *testing.T) {
	removing := &client.APIError{StatusCode: 409, Message: "This service still has a volume at /data that is being removed. Try again in a minute."}
	taken := &client.APIError{StatusCode: 409, Message: "This service already has a volume at /data."}

	calls := 0
	err := createVolumeWhenPathFree(context.Background(), func() error {
		calls++
		if calls < 3 {
			return removing
		}
		return nil
	}, time.Second, time.Millisecond)
	if err != nil || calls != 3 {
		t.Fatalf("retry until the path is free: err=%v calls=%d", err, calls)
	}

	calls = 0
	err = createVolumeWhenPathFree(context.Background(), func() error { calls++; return taken }, time.Second, time.Millisecond)
	if !errors.Is(err, taken) || calls != 1 {
		t.Fatalf("a live clash is not retried: err=%v calls=%d", err, calls)
	}

	err = createVolumeWhenPathFree(context.Background(), func() error { return removing }, 20*time.Millisecond, 5*time.Millisecond)
	if !errors.Is(err, removing) {
		t.Fatalf("gives up after the limit with the API's message: %v", err)
	}
}
