package provider

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerDataSource(NewServiceDataSource) }

var _ datasource.DataSource = &serviceDataSource{}

// NewServiceDataSource is the hoststack_service data source.
func NewServiceDataSource() datasource.DataSource { return &serviceDataSource{} }

type serviceDataSource struct{ data *ProviderData }

type serviceDataModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	ProjectID     types.String `tfsdk:"project_id"`
	EnvironmentID types.String `tfsdk:"environment_id"`
	PublicID      types.String `tfsdk:"public_id"`
	Type          types.String `tfsdk:"type"`
	Slug          types.String `tfsdk:"slug"`
	Status        types.String `tfsdk:"status"`
	InternalURL   types.String `tfsdk:"internal_url"`
	Plan          types.String `tfsdk:"plan"`
	GithubRepo    types.String `tfsdk:"github_repo"`
	GitRepoURL    types.String `tfsdk:"git_repo_url"`
	DockerImage   types.String `tfsdk:"docker_image"`
	Branch        types.String `tfsdk:"branch"`
	RootDirectory types.String `tfsdk:"root_directory"`
	Runtime       types.String `tfsdk:"runtime"`
	AutoDeploy    types.Bool   `tfsdk:"auto_deploy"`
	Port          types.Int64  `tfsdk:"port"`
	MachineID     types.String `tfsdk:"machine_id"`
}

func (d *serviceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service"
}

func (d *serviceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computed := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	lookup := func(desc string, v ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Optional: true, Computed: true, Validators: v}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up an existing service by `id`, or by `name` — narrowed by `project_id` and `environment_id` " +
			"when the same name exists in several projects or environments.",
		Attributes: map[string]schema.Attribute{
			"id": lookup("Numeric service id. Give this or `name`.",
				append(numericIDValidators(), stringvalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")))...),
			"name":           lookup("Service name. Give this or `id`.", stringvalidator.LengthBetween(1, 100)),
			"project_id":     lookup("Project to search in when looking up by name.", numericIDValidators()...),
			"environment_id": lookup("Environment to search in when looking up by name.", numericIDValidators()...),
			"public_id":      computed("Public service id (`svc_…`)."),
			"type":           computed("Service type."),
			"slug":           computed("URL-safe name."),
			"status":         computed("Current status."),
			"internal_url":   computed("The service's platform hostname."),
			"plan":           computed("Size tier."),
			"github_repo":    computed("Connected GitHub repository (`owner/name`), when it builds from one."),
			"git_repo_url":   computed("Git URL it builds from, when it builds from one."),
			"docker_image":   computed("Prebuilt image it runs, when it runs one."),
			"branch":         computed("Branch it builds from."),
			"root_directory": computed("Directory inside the repository it builds from."),
			"runtime":        computed("Language runtime."),
			"auto_deploy":    schema.BoolAttribute{MarkdownDescription: "Whether pushes deploy automatically.", Computed: true},
			"port":           schema.Int64Attribute{MarkdownDescription: "Port the app listens on.", Computed: true},
			"machine_id":     computed("Own machine the service is pinned to, if any."),
		},
	}
}

func (d *serviceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureDataSource(req, resp)
}

func (d *serviceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg serviceDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := cfg.ID.ValueString()
	if !known(cfg.ID) {
		found, err := d.findByName(ctx, &cfg)
		if err != nil {
			resp.Diagnostics.AddError("Service not found", err.Error())
			return
		}
		id = found
	}
	s, err := getService(ctx, d.data, id)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read service", err.Error())
		return
	}
	var c struct {
		Config apiServiceConfig `json:"config"`
	}
	if err := d.data.do(ctx, "GET", d.data.servicePath(id, "/config"), nil, &c); err != nil {
		resp.Diagnostics.AddError("Failed to read service settings", err.Error())
		return
	}
	full := emptyServiceModel()
	setServiceModel(full, s, &c.Config)
	out := serviceDataModel{
		ID: full.ID, Name: full.Name, ProjectID: full.ProjectID, EnvironmentID: full.EnvironmentID,
		PublicID: full.PublicID, Type: full.Type, Slug: full.Slug, Status: full.Status, InternalURL: full.InternalURL,
		Plan: full.Plan, GithubRepo: full.GithubRepo, GitRepoURL: full.GitRepoURL, DockerImage: full.DockerImage,
		Branch: full.Branch, RootDirectory: full.RootDirectory, Runtime: full.Runtime, AutoDeploy: full.AutoDeploy,
		Port: full.Port, MachineID: full.MachineID,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

func (d *serviceDataSource) findByName(ctx context.Context, cfg *serviceDataModel) (string, error) {
	q := url.Values{}
	if known(cfg.ProjectID) {
		q.Set("projectId", cfg.ProjectID.ValueString())
	}
	if known(cfg.EnvironmentID) {
		q.Set("environmentId", cfg.EnvironmentID.ValueString())
	}
	p := d.data.teamPath("/api/services/%s")
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	var out struct {
		Services []struct {
			ID            int64  `json:"id"`
			Name          string `json:"name"`
			ProjectID     int64  `json:"projectId"`
			EnvironmentID int64  `json:"environmentId"`
		} `json:"services"`
	}
	if err := d.data.do(ctx, "GET", p, nil, &out); err != nil {
		return "", err
	}
	name := cfg.Name.ValueString()
	var matches []string
	for _, s := range out.Services {
		if s.Name == name {
			matches = append(matches, fmt.Sprintf("%d (project %d, environment %d)", s.ID, s.ProjectID, s.EnvironmentID))
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no service named %q in this team%s", name, scopeText(cfg))
	case 1:
		return strings.SplitN(matches[0], " ", 2)[0], nil
	default:
		return "", fmt.Errorf("%d services are named %q%s: %s — set project_id and environment_id to pick one",
			len(matches), name, scopeText(cfg), strings.Join(matches, ", "))
	}
}

func scopeText(cfg *serviceDataModel) string {
	var parts []string
	if known(cfg.ProjectID) {
		parts = append(parts, "project "+cfg.ProjectID.ValueString())
	}
	if known(cfg.EnvironmentID) {
		parts = append(parts, "environment "+cfg.EnvironmentID.ValueString())
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}
