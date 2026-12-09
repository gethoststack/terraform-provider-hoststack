package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewProjectResource) }

var (
	_ resource.Resource                = &projectResource{}
	_ resource.ResourceWithImportState = &projectResource{}
)

// NewProjectResource is the hoststack_project resource.
func NewProjectResource() resource.Resource { return &projectResource{} }

type projectResource struct{ data *ProviderData }

type projectModel struct {
	ID                      types.String `tfsdk:"id"`
	PublicID                types.String `tfsdk:"public_id"`
	Name                    types.String `tfsdk:"name"`
	Description             types.String `tfsdk:"description"`
	Region                  types.String `tfsdk:"region"`
	Slug                    types.String `tfsdk:"slug"`
	ProductionEnvironmentID types.String `tfsdk:"production_environment_id"`
}

type apiProject struct {
	ID          int64   `json:"id"`
	PublicID    string  `json:"publicId"`
	Name        string  `json:"name"`
	Slug        string  `json:"slug"`
	Description *string `json:"description"`
	Region      string  `json:"region"`
}

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A project groups the services, databases and environments of one application. " +
			"Every new project starts with a protected `Production` environment, exposed as `production_environment_id`.",
		Attributes: map[string]schema.Attribute{
			"id":        idAttribute("Numeric project id."),
			"public_id": publicIDAttribute("Public project id (`prj_…`)."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Project name (1–100 characters).",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Free-text description (up to 500 characters).",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtMost(500)},
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "Region the project's managed resources run in. Changing it replaces the project. Defaults to `eu-central-1`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("eu-central-1"),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "URL slug derived from the name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"production_environment_id": schema.StringAttribute{
				MarkdownDescription: "Id of the project's default `Production` environment, created with the project.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"name": plan.Name.ValueString(), "region": plan.Region.ValueString()}
	if known(plan.Description) {
		body["description"] = plan.Description.ValueString()
	}
	var out struct {
		Project apiProject `json:"project"`
	}
	if err := r.data.do(ctx, "POST", r.data.teamPath("/api/projects/%s"), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to create project", err.Error())
		return
	}
	plan.ID = idString(out.Project.ID)
	r.refresh(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.load(ctx, &state); err != nil {
		readFailed(ctx, err, "project", resp)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"name": plan.Name.ValueString(), "description": plan.Description.ValueString()}
	if err := r.data.do(ctx, "PATCH", r.data.teamPath("/api/projects/%s/%s", plan.ID.ValueString()), body, nil); err != nil {
		resp.Diagnostics.AddError("Failed to update project", err.Error())
		return
	}
	r.refresh(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.teamPath("/api/projects/%s/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "project", &resp.Diagnostics)
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importNumericID(ctx, req, resp, func(publicID string) (int64, error) {
		return lookupPublicID(ctx, r.data, r.data.teamPath("/api/projects/%s"), publicID,
			func(o *struct {
				Projects []idPair `json:"projects"`
			}) []idPair {
				return o.Projects
			})
	})
}

func (r *projectResource) refresh(ctx context.Context, m *projectModel, diags interface{ AddError(string, string) }) {
	if err := r.load(ctx, m); err != nil {
		diags.AddError("Failed to read project", err.Error())
	}
}

// load reads the project and its default environment into m.
func (r *projectResource) load(ctx context.Context, m *projectModel) error {
	var out struct {
		Project apiProject `json:"project"`
	}
	if err := r.data.do(ctx, "GET", r.data.teamPath("/api/projects/%s/%s", m.ID.ValueString()), nil, &out); err != nil {
		return err
	}
	p := out.Project
	m.PublicID = types.StringValue(p.PublicID)
	m.Name = types.StringValue(p.Name)
	m.Slug = types.StringValue(p.Slug)
	m.Region = types.StringValue(p.Region)
	if p.Description == nil || *p.Description == "" {
		// Keep "" and null apart only as far as the config does: both mean no description.
		if !(known(m.Description) && m.Description.ValueString() == "") {
			m.Description = types.StringNull()
		}
	} else {
		m.Description = types.StringValue(*p.Description)
	}

	envs, err := listEnvironments(ctx, r.data, m.ID.ValueString())
	if err != nil {
		return err
	}
	m.ProductionEnvironmentID = types.StringNull()
	for _, e := range envs {
		if e.IsDefault {
			m.ProductionEnvironmentID = idString(e.ID)
			break
		}
	}
	return nil
}
