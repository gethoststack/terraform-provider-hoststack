package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
)

func teamsServer(t *testing.T, body string) *client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/teams" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return client.New(srv.URL, "k", "test")
}

const twoTeams = `{"teams":[
 {"id":4,"publicId":"team_agency","slug":"agency","viaTeamId":null},
 {"id":9,"publicId":"team_client","slug":"client-co","viaTeamId":4}]}`

func TestResolveTeam(t *testing.T) {
	ctx := context.Background()
	cases := []struct{ in, want, wantErr string }{
		{in: "", want: "4"},            // the key's own team, not the client it manages
		{in: "team_client", want: "9"}, // public id
		{in: "Client-Co", want: "9"},   // slug, case-insensitive
		{in: "nope", wantErr: "no team \"nope\""},
	}
	for _, tc := range cases {
		got, err := resolveTeam(ctx, teamsServer(t, twoTeams), tc.in)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%q: err = %v, want %q", tc.in, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%q: got %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

func TestResolveTeamNumericSkipsLookup(t *testing.T) {
	// A numeric id never calls the API (the server would fail the test).
	c := client.New("http://127.0.0.1:1", "k", "test")
	got, err := resolveTeam(context.Background(), c, "42")
	if err != nil || got != "42" {
		t.Fatalf("got %q, %v", got, err)
	}
}
