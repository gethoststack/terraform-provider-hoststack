package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerDataSource(NewProjectDataSource) }

var _ datasource.DataSourceWithConfigValidators = &projectDataSource{}

// NewProjectDataSource is the hoststack_project data source.
func NewProjectDataSource() datasource.DataSource { return &projectDataSource{} }

type projectDataSource struct{ data *ProviderData }

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Look up an existing project by `id` or by `name`, for instance to add resources to a project managed elsewhere.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Numeric project id. Set exactly one of `id` and `name`.",
				Optional:            true,
				Computed:            true,
				Validators:          numericIDValidators(),
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Project name (exact match). Fails when no project, or more than one, has it.",
				Optional:            true,
				Computed:            true,
			},
			"public_id":   schema.StringAttribute{MarkdownDescription: "Public project id (`prj_…`).", Computed: true},
			"slug":        schema.StringAttribute{MarkdownDescription: "URL slug.", Computed: true},
			"description": schema.StringAttribute{MarkdownDescription: "Description, if any.", Computed: true},
			"region":      schema.StringAttribute{MarkdownDescription: "Region.", Computed: true},
			"production_environment_id": schema.StringAttribute{
				MarkdownDescription: "Id of the project's default (Production) environment.",
				Computed:            true,
			},
		},
	}
}

func (d *projectDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")),
	}
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureDataSource(req, resp)
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !known(m.ID) {
		var out struct {
			Projects []apiProject `json:"projects"`
		}
		if err := d.data.do(ctx, "GET", d.data.teamPath("/api/projects/%s"), nil, &out); err != nil {
			resp.Diagnostics.AddError("Failed to list projects", err.Error())
			return
		}
		var ids []int64
		for _, p := range out.Projects {
			if p.Name == m.Name.ValueString() {
				ids = append(ids, p.ID)
			}
		}
		id, err := exactlyOne(ids, "project", m.Name.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Project not found", err.Error())
			return
		}
		m.ID = types.StringValue(strconv.FormatInt(id, 10))
	}
	pr := &projectResource{data: d.data}
	if err := pr.load(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Failed to read project", err.Error())
		return
	}
	if m.Description.IsUnknown() {
		m.Description = types.StringNull()
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// exactlyOne picks the single id a name lookup found.
func exactlyOne(ids []int64, kind, name string) (int64, error) {
	switch len(ids) {
	case 0:
		return 0, fmt.Errorf("no %s named %q in this team", kind, name)
	case 1:
		return ids[0], nil
	default:
		return 0, fmt.Errorf("%d %ss are named %q; look it up by id instead", len(ids), kind, name)
	}
}
