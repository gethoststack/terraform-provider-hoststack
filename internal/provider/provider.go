// Package provider implements the HostStack Terraform provider.
package provider

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ provider.Provider = &HostStackProvider{}

// HostStackProvider is the provider implementation.
type HostStackProvider struct {
	version string
}

type providerModel struct {
	Endpoint types.String `tfsdk:"endpoint"`
	APIKey   types.String `tfsdk:"api_key"`
	TeamID   types.String `tfsdk:"team_id"`
}

// ProviderData is what every resource and data source receives in Configure.
type ProviderData struct {
	Client *client.Client
	// TeamID is the numeric team id every API path is scoped to.
	TeamID string
}

// New returns a constructor for the provider at the given version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &HostStackProvider{version: version}
	}
}

func (p *HostStackProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "hoststack"
	resp.Version = p.version
}

func (p *HostStackProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage [HostStack](https://hoststack.dev) projects, environments, services, databases, " +
			"domains, DNS and alerting as code.\n\n" +
			"Create an API key with **full access** under Settings → API keys in the dashboard. " +
			"Every resource is created in one team: the API key's own team, unless `team_id` names another " +
			"team the key may act on (an agency key and its client teams).",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "API endpoint. Defaults to the `HOSTSTACK_API_URL` environment variable, then `https://hoststack.dev`.",
				Optional:            true,
			},
			"api_key": schema.StringAttribute{
				MarkdownDescription: "API key (`hs_live_…`). Defaults to the `HOSTSTACK_API_KEY` environment variable.",
				Optional:            true,
				Sensitive:           true,
			},
			"team_id": schema.StringAttribute{
				MarkdownDescription: "Team to manage: its numeric id, its `team_…` public id, or its slug. " +
					"Defaults to the `HOSTSTACK_TEAM_ID` environment variable, then to the API key's own team.",
				Optional: true,
			},
		},
	}
}

func (p *HostStackProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.Endpoint.IsUnknown() || cfg.APIKey.IsUnknown() || cfg.TeamID.IsUnknown() {
		resp.Diagnostics.AddError("Provider configuration not known yet",
			"endpoint, api_key and team_id must be known when the plan is made; they cannot come from a resource that does not exist yet.")
		return
	}

	endpoint := firstNonEmpty(cfg.Endpoint.ValueString(), os.Getenv("HOSTSTACK_API_URL"), client.DefaultEndpoint)
	apiKey := firstNonEmpty(cfg.APIKey.ValueString(), os.Getenv("HOSTSTACK_API_KEY"))
	team := firstNonEmpty(cfg.TeamID.ValueString(), os.Getenv("HOSTSTACK_TEAM_ID"))

	if apiKey == "" {
		resp.Diagnostics.AddError("Missing API key",
			"Set api_key in the provider block or the HOSTSTACK_API_KEY environment variable. "+
				"Create a key with full access under Settings → API keys at https://hoststack.dev.")
		return
	}

	c := client.New(endpoint, apiKey, "terraform-provider-hoststack/"+p.version)
	teamID, err := resolveTeam(ctx, c, team)
	if err != nil {
		resp.Diagnostics.AddError("Could not determine the HostStack team", err.Error())
		return
	}

	data := &ProviderData{Client: c, TeamID: teamID}
	resp.ResourceData = data
	resp.DataSourceData = data
}

type authTeam struct {
	ID       int64  `json:"id"`
	PublicID string `json:"publicId"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	// ViaTeamID is set on a client team an agency key reaches through its own team.
	ViaTeamID *int64 `json:"viaTeamId"`
}

// resolveTeam turns whatever the user gave (numeric id, team_… id, slug, or
// nothing) into the numeric id the API paths use. A numeric id is trusted as
// is, so a plan does not need an extra call per run; anything else is looked
// up among the teams this key can act on.
func resolveTeam(ctx context.Context, c *client.Client, team string) (string, error) {
	if _, err := strconv.ParseInt(team, 10, 64); err == nil && team != "" {
		return team, nil
	}
	var out struct {
		Teams []authTeam `json:"teams"`
	}
	if err := c.Do(ctx, "GET", "/api/auth/teams", nil, &out); err != nil {
		return "", fmt.Errorf("listing the teams this API key can act on: %w", err)
	}
	if team == "" {
		// An API key belongs to exactly one team; the others it lists are
		// client teams reached through it.
		var own []authTeam
		for _, t := range out.Teams {
			if t.ViaTeamID == nil {
				own = append(own, t)
			}
		}
		if len(own) == 1 {
			return strconv.FormatInt(own[0].ID, 10), nil
		}
		return "", fmt.Errorf("this API key can act on %d teams; set team_id (or HOSTSTACK_TEAM_ID) to pick one", len(out.Teams))
	}
	names := make([]string, 0, len(out.Teams))
	for _, t := range out.Teams {
		if t.PublicID == team || strings.EqualFold(t.Slug, team) {
			return strconv.FormatInt(t.ID, 10), nil
		}
		names = append(names, fmt.Sprintf("%s (%s)", t.Slug, t.PublicID))
	}
	sort.Strings(names)
	return "", fmt.Errorf("no team %q among the teams this API key can act on: %s", team, strings.Join(names, ", "))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

var (
	registryMu  sync.Mutex
	resources   []func() resource.Resource
	dataSources []func() datasource.DataSource
)

// registerResource adds a resource constructor; each resource file calls it
// from init so files can be added without touching this one.
func registerResource(f func() resource.Resource) {
	registryMu.Lock()
	defer registryMu.Unlock()
	resources = append(resources, f)
}

func registerDataSource(f func() datasource.DataSource) {
	registryMu.Lock()
	defer registryMu.Unlock()
	dataSources = append(dataSources, f)
}

func (p *HostStackProvider) Resources(_ context.Context) []func() resource.Resource {
	registryMu.Lock()
	defer registryMu.Unlock()
	return append([]func() resource.Resource(nil), resources...)
}

func (p *HostStackProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	registryMu.Lock()
	defer registryMu.Unlock()
	return append([]func() datasource.DataSource(nil), dataSources...)
}
