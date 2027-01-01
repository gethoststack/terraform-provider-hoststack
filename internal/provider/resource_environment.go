package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewEnvironmentResource) }

var (
	_ resource.Resource                = &environmentResource{}
	_ resource.ResourceWithImportState = &environmentResource{}
)

// NewEnvironmentResource is the hoststack_environment resource.
func NewEnvironmentResource() resource.Resource { return &environmentResource{} }

type environmentResource struct{ data *ProviderData }

type environmentModel struct {
	ID          types.String `tfsdk:"id"`
	PublicID    types.String `tfsdk:"public_id"`
	ProjectID   types.String `tfsdk:"project_id"`
	Name        types.String `tfsdk:"name"`
	Type        types.String `tfsdk:"type"`
	IsProtected types.Bool   `tfsdk:"is_protected"`
	IsDefault   types.Bool   `tfsdk:"is_default"`
}

type apiEnvironment struct {
	ID          int64  `json:"id"`
	PublicID    string `json:"publicId"`
	ProjectID   int64  `json:"projectId"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	IsDefault   bool   `json:"isDefault"`
	IsProtected bool   `json:"isProtected"`
}

var environmentTypes = []string{"production", "staging", "development", "preview"}

func listEnvironments(ctx context.Context, d *ProviderData, projectID string) ([]apiEnvironment, error) {
	var out struct {
		Environments []apiEnvironment `json:"environments"`
	}
	if err := d.do(ctx, "GET", d.teamPath("/api/environments/%s/%s", projectID), nil, &out); err != nil {
		return nil, err
	}
	return out.Environments, nil
}

func (r *environmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (r *environmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An environment inside a project (staging, development, preview…). Services and databases " +
			"are placed in one with their `environment_id`.\n\n" +
			"A project's default `Production` environment is created with the project; read its id from " +
			"`hoststack_project.production_environment_id` rather than declaring it here.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Numeric environment id."),
			"public_id":  publicIDAttribute("Public environment id (`env_…`)."),
			"project_id": parentIDAttribute("Project the environment belongs to. Changing it replaces the environment."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Environment name (1–64 characters), unique within the project.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 64)},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "One of `production`, `staging`, `development`, `preview`. Changing it replaces the environment.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(environmentTypes...)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"is_protected": schema.BoolAttribute{
				MarkdownDescription: "Protected environments refuse deletion until protection is turned off. Left out of the config, " +
					"the current setting is kept, so protection turned on in the dashboard stays on; removing the line does not " +
					"turn it off. A new environment starts with `false`.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"is_default": schema.BoolAttribute{
				MarkdownDescription: "Whether this is the project's default environment, where services land when no environment is given.",
				Computed:            true,
			},
		},
	}
}

func (r *environmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *environmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan environmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"name":        plan.Name.ValueString(),
		"type":        plan.Type.ValueString(),
		"isProtected": plan.IsProtected.ValueBool(),
	}
	var out struct {
		Environment apiEnvironment `json:"environment"`
	}
	if err := r.data.do(ctx, "POST", r.data.teamPath("/api/environments/%s/%s", plan.ProjectID.ValueString()), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to create environment", err.Error())
		return
	}
	setEnvironmentModel(&plan, out.Environment)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *environmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state environmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		Environment apiEnvironment `json:"environment"`
	}
	err := r.data.do(ctx, "GET", r.data.teamPath("/api/environments/%s/%s/%s", state.ProjectID.ValueString(), state.ID.ValueString()), nil, &out)
	if err != nil {
		readFailed(ctx, err, "environment", resp)
		return
	}
	setEnvironmentModel(&state, out.Environment)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *environmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state environmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"name": plan.Name.ValueString()}
	// Sent only when it changes: with -refresh=false the state can be older than
	// a protection turned on in the dashboard.
	if !plan.IsProtected.Equal(state.IsProtected) {
		body["isProtected"] = plan.IsProtected.ValueBool()
	}
	var out struct {
		Environment apiEnvironment `json:"environment"`
	}
	err := r.data.do(ctx, "PATCH", r.data.teamPath("/api/environments/%s/%s/%s", plan.ProjectID.ValueString(), plan.ID.ValueString()), body, &out)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update environment", err.Error())
		return
	}
	setEnvironmentModel(&plan, out.Environment)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *environmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state environmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.teamPath("/api/environments/%s/%s/%s", state.ProjectID.ValueString(), state.ID.ValueString()), nil, nil)
	deleteFailed(err, "environment", &resp.Diagnostics)
}

// ImportState takes "<project_id>/<environment_id>".
func (r *environmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := splitImportID(req.ID, 2, "<project_id>/<environment_id>", &resp.Diagnostics)
	if parts == nil {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("id"), parts[1])...)
}

func setEnvironmentModel(m *environmentModel, e apiEnvironment) {
	m.ID = idString(e.ID)
	m.PublicID = types.StringValue(e.PublicID)
	m.ProjectID = types.StringValue(fmt.Sprint(e.ProjectID))
	m.Name = types.StringValue(e.Name)
	m.Type = types.StringValue(e.Type)
	m.IsProtected = types.BoolValue(e.IsProtected)
	m.IsDefault = types.BoolValue(e.IsDefault)
}
