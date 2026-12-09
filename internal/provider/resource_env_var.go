package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewEnvVarResource) }

var (
	_ resource.Resource                = &envVarResource{}
	_ resource.ResourceWithImportState = &envVarResource{}
)

// NewEnvVarResource is the hoststack_env_var resource.
func NewEnvVarResource() resource.Resource { return &envVarResource{} }

type envVarResource struct{ data *ProviderData }

type envVarModel struct {
	ID        types.String `tfsdk:"id"`
	ServiceID types.String `tfsdk:"service_id"`
	Key       types.String `tfsdk:"key"`
	Value     types.String `tfsdk:"value"`
	IsSecret  types.Bool   `tfsdk:"is_secret"`
	Target    types.String `tfsdk:"target"`
}

type apiEnvVar struct {
	ID       int64  `json:"id"`
	Key      string `json:"key"`
	Value    string `json:"value"`
	Target   string `json:"target"`
	IsSecret bool   `json:"isSecret"`
}

// secretMask is what the API returns in place of a secret's value.
const secretMask = "••••••"

func (r *envVarResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_env_var"
}

func (r *envVarResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "One environment variable on a service. Variables reach the running service on its **next deploy**; " +
			"creating or changing one does not redeploy by itself.\n\n" +
			"A secret's value is never returned by the API, so a secret changed outside Terraform is not detected " +
			"(a plain variable's value is). Import with `<service_id>/<KEY>`.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Numeric id of the variable."),
			"service_id": parentIDAttribute("Service the variable belongs to. Changing it replaces the variable."),
			"key": schema.StringAttribute{
				MarkdownDescription: "Variable name: letters, digits and underscores, not starting with a digit (up to 256 characters). " +
					"Unique per service. Changing it replaces the variable.",
				Required: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 256),
					stringvalidator.RegexMatches(regexpEnvKey, "must start with a letter or underscore and contain only letters, digits and underscores")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "Value (up to 32 KiB). Marked sensitive, so it is hidden in plan output.",
				Required:            true,
				Sensitive:           true,
				Validators:          []validator.String{stringvalidator.LengthAtMost(32768)},
			},
			"is_secret": schema.BoolAttribute{
				MarkdownDescription: "Store the value as a secret: masked in the dashboard, the API and logs. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"target": schema.StringAttribute{
				MarkdownDescription: "Where the variable is visible: `runtime`, `build`, or `both` (default).",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("both"),
				Validators:          []validator.String{stringvalidator.OneOf("runtime", "build", "both")},
			},
		},
	}
}

func (r *envVarResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *envVarResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan envVarModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"key":      plan.Key.ValueString(),
		"value":    plan.Value.ValueString(),
		"isSecret": plan.IsSecret.ValueBool(),
		"target":   plan.Target.ValueString(),
	}
	var out struct {
		EnvVar apiEnvVar `json:"envVar"`
	}
	if err := r.data.do(ctx, "POST", r.data.servicePath(plan.ServiceID.ValueString(), "/env"), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to create environment variable", err.Error()+
			"\n\nIf the variable already exists on the service, import it: terraform import <address> "+
			plan.ServiceID.ValueString()+"/"+plan.Key.ValueString())
		return
	}
	setEnvVarModel(&plan, out.EnvVar)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *envVarResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state envVarModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.find(ctx, &state)
	if err != nil {
		readFailed(ctx, err, "environment variable", resp)
		return
	}
	if v == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	// After an import there is no value in state yet: fetch a secret's
	// plaintext once, so the import is complete. (Each reveal is written to
	// the team's activity log, which is why plain reads never do it.)
	if v.IsSecret && state.Value.IsNull() {
		var out struct {
			Value string `json:"value"`
		}
		if err := r.data.do(ctx, "GET", r.data.servicePath(state.ServiceID.ValueString(), "/env/%s/reveal", idStr(v.ID)), nil, &out); err != nil {
			resp.Diagnostics.AddError("Failed to read the secret's value", err.Error())
			return
		}
		v.Value = out.Value
		v.IsSecret = true
		state.Value = types.StringValue(out.Value)
	}
	setEnvVarModel(&state, *v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// find lists the service's variables and picks this one: by id, or by key
// right after an import.
func (r *envVarResource) find(ctx context.Context, m *envVarModel) (*apiEnvVar, error) {
	var out struct {
		EnvVars []apiEnvVar `json:"envVars"`
	}
	if err := r.data.do(ctx, "GET", r.data.servicePath(m.ServiceID.ValueString(), "/env"), nil, &out); err != nil {
		return nil, err
	}
	for i, v := range out.EnvVars {
		if known(m.ID) && idStr(v.ID) == m.ID.ValueString() {
			return &out.EnvVars[i], nil
		}
		if !known(m.ID) && v.Key == m.Key.ValueString() {
			return &out.EnvVars[i], nil
		}
	}
	return nil, nil
}

func (r *envVarResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state envVarModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"value":    plan.Value.ValueString(),
		"isSecret": plan.IsSecret.ValueBool(),
		"target":   plan.Target.ValueString(),
	}
	var out struct {
		EnvVar apiEnvVar `json:"envVar"`
	}
	if err := r.data.do(ctx, "PATCH", r.data.servicePath(state.ServiceID.ValueString(), "/env/%s", state.ID.ValueString()), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to update environment variable", err.Error())
		return
	}
	setEnvVarModel(&plan, out.EnvVar)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *envVarResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state envVarModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.servicePath(state.ServiceID.ValueString(), "/env/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "environment variable", &resp.Diagnostics)
}

// ImportState takes "<service_id>/<KEY>".
func (r *envVarResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	key := importServiceChild(ctx, req, resp, "<service_id>/<KEY>")
	if key == "" {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("key"), key)...)
}

// setEnvVarModel stores what the API returned, except a masked secret
// value: the configured value is kept instead.
func setEnvVarModel(m *envVarModel, v apiEnvVar) {
	m.ID = idString(v.ID)
	m.Key = types.StringValue(v.Key)
	m.IsSecret = types.BoolValue(v.IsSecret)
	m.Target = types.StringValue(v.Target)
	if !(v.IsSecret && v.Value == secretMask) {
		m.Value = types.StringValue(v.Value)
	}
}

func idStr(n int64) string { return fmt.Sprint(n) }
