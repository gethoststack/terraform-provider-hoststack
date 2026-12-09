package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
)

func init() { registerDataSource(NewEnvironmentDataSource) }

var _ datasource.DataSourceWithConfigValidators = &environmentDataSource{}

// NewEnvironmentDataSource is the hoststack_environment data source.
func NewEnvironmentDataSource() datasource.DataSource { return &environmentDataSource{} }

type environmentDataSource struct{ data *ProviderData }

func (d *environmentDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (d *environmentDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Look up an environment of a project by `id` or by `name` — for example a project's `Production` environment, or a `staging` environment created in the dashboard.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.StringAttribute{
				MarkdownDescription: "Project the environment belongs to.",
				Required:            true,
				Validators:          numericIDValidators(),
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "Numeric environment id. Set exactly one of `id` and `name`.",
				Optional:            true,
				Computed:            true,
				Validators:          numericIDValidators(),
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Environment name (exact match; names are unique within a project).",
				Optional:            true,
				Computed:            true,
			},
			"public_id":    schema.StringAttribute{MarkdownDescription: "Public environment id (`env_…`).", Computed: true},
			"type":         schema.StringAttribute{MarkdownDescription: "`production`, `staging`, `development` or `preview`.", Computed: true},
			"is_protected": schema.BoolAttribute{MarkdownDescription: "Whether deletion is refused until protection is turned off.", Computed: true},
			"is_default":   schema.BoolAttribute{MarkdownDescription: "Whether this is the project's default environment.", Computed: true},
		},
	}
}

func (d *environmentDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")),
	}
}

func (d *environmentDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureDataSource(req, resp)
}

func (d *environmentDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m environmentModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	envs, err := listEnvironments(ctx, d.data, m.ProjectID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to list environments", err.Error())
		return
	}
	for _, e := range envs {
		if (known(m.ID) && idString(e.ID).Equal(m.ID)) || (known(m.Name) && e.Name == m.Name.ValueString()) {
			setEnvironmentModel(&m, e)
			resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
			return
		}
	}
	what := fmt.Sprintf("id %s", m.ID.ValueString())
	if known(m.Name) {
		what = fmt.Sprintf("name %q", m.Name.ValueString())
	}
	resp.Diagnostics.AddError("Environment not found", fmt.Sprintf("project %s has no environment with %s", m.ProjectID.ValueString(), what))
}
