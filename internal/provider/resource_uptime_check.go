package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewUptimeCheckResource) }

var (
	_ resource.Resource                = &uptimeCheckResource{}
	_ resource.ResourceWithImportState = &uptimeCheckResource{}
)

// NewUptimeCheckResource is the hoststack_uptime_check resource.
func NewUptimeCheckResource() resource.Resource { return &uptimeCheckResource{} }

type uptimeCheckResource struct{ data *ProviderData }

type uptimeCheckModel struct {
	ID               types.String `tfsdk:"id"`
	PublicID         types.String `tfsdk:"public_id"`
	ServiceID        types.String `tfsdk:"service_id"`
	Enabled          types.Bool   `tfsdk:"enabled"`
	Path             types.String `tfsdk:"path"`
	Method           types.String `tfsdk:"method"`
	ExpectedStatus   types.Int64  `tfsdk:"expected_status"`
	TimeoutMs        types.Int64  `tfsdk:"timeout_ms"`
	IntervalSeconds  types.Int64  `tfsdk:"interval_seconds"`
	FailureThreshold types.Int64  `tfsdk:"failure_threshold"`
	Status           types.String `tfsdk:"status"`
}

type apiUptimeCheck struct {
	PublicID         string `json:"publicId"`
	ServiceID        int64  `json:"serviceId"`
	Enabled          bool   `json:"enabled"`
	Path             string `json:"path"`
	Method           string `json:"method"`
	ExpectedStatus   int64  `json:"expectedStatus"`
	TimeoutMs        int64  `json:"timeoutMs"`
	IntervalSeconds  int64  `json:"intervalSeconds"`
	FailureThreshold int64  `json:"failureThreshold"`
	Status           string `json:"status"`
}

func (r *uptimeCheckResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_uptime_check"
}

func (r *uptimeCheckResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An uptime check: HostStack requests the service's primary domain on a schedule and alerts the team's " +
			"notification channels when it stops answering. One per service, and only for services with a public URL " +
			"(`web_service` and `static_site`). Import with the service id.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Same as `service_id`: a service has at most one uptime check."),
			"public_id":  publicIDAttribute("Public id of the check (`upc_…`)."),
			"service_id": parentIDAttribute("Service to check. Changing it replaces the check."),
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the check runs. Defaults to `true`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"path": schema.StringAttribute{
				MarkdownDescription: "Path to request on the service's primary domain. Defaults to `/`.",
				Optional:            true, Computed: true, Default: stringdefault.StaticString("/"),
				Validators: []validator.String{stringvalidator.LengthBetween(1, 500),
					stringvalidator.RegexMatches(regexpAbsPathLoose, "must start with /")},
			},
			"method": schema.StringAttribute{
				MarkdownDescription: "`GET` (default) or `HEAD` — a check repeats forever, so only safe methods are allowed.",
				Optional:            true, Computed: true, Default: stringdefault.StaticString("GET"),
				Validators: []validator.String{stringvalidator.OneOf("GET", "HEAD")},
			},
			"expected_status": schema.Int64Attribute{
				MarkdownDescription: "HTTP status that counts as up (100–599). Defaults to `200`.",
				Optional:            true, Computed: true, Default: int64default.StaticInt64(200),
				Validators: []validator.Int64{int64validator.Between(100, 599)},
			},
			"timeout_ms": schema.Int64Attribute{
				MarkdownDescription: "Milliseconds before a request counts as failed (1000–60000). Defaults to `10000`.",
				Optional:            true, Computed: true, Default: int64default.StaticInt64(10000),
				Validators: []validator.Int64{int64validator.Between(1000, 60000)},
			},
			"interval_seconds": schema.Int64Attribute{
				MarkdownDescription: "Seconds between checks (30–3600). Defaults to `60`.",
				Optional:            true, Computed: true, Default: int64default.StaticInt64(60),
				Validators: []validator.Int64{int64validator.Between(30, 3600)},
			},
			"failure_threshold": schema.Int64Attribute{
				MarkdownDescription: "Consecutive failures before the service counts as down and an alert is sent (1–10). Defaults to `3`.",
				Optional:            true, Computed: true, Default: int64default.StaticInt64(3),
				Validators: []validator.Int64{int64validator.Between(1, 10)},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Last known result: `unknown` (not checked yet), `up`, `down`, `unresolvable` (no active domain) or `paused`.",
				Computed:            true,
			},
		},
	}
}

func (r *uptimeCheckResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

// put writes the whole check. The endpoint resets every field it is not
// given to its default, so all of them are always sent.
func (r *uptimeCheckResource) put(ctx context.Context, m *uptimeCheckModel) (*apiUptimeCheck, error) {
	body := map[string]any{
		"enabled":          m.Enabled.ValueBool(),
		"path":             m.Path.ValueString(),
		"method":           m.Method.ValueString(),
		"expectedStatus":   m.ExpectedStatus.ValueInt64(),
		"timeoutMs":        m.TimeoutMs.ValueInt64(),
		"intervalSeconds":  m.IntervalSeconds.ValueInt64(),
		"failureThreshold": m.FailureThreshold.ValueInt64(),
	}
	var out struct {
		Check apiUptimeCheck `json:"check"`
	}
	if err := r.data.do(ctx, "PUT", r.data.servicePath(m.ServiceID.ValueString(), "/uptime-check"), body, &out); err != nil {
		return nil, err
	}
	return &out.Check, nil
}

func (r *uptimeCheckResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan uptimeCheckModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := r.put(ctx, &plan)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create uptime check", err.Error())
		return
	}
	setUptimeCheckModel(&plan, c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *uptimeCheckResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state uptimeCheckModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		Check *apiUptimeCheck `json:"check"`
	}
	if err := r.data.do(ctx, "GET", r.data.servicePath(state.ServiceID.ValueString(), "/uptime-check"), nil, &out); err != nil {
		readFailed(ctx, err, "uptime check", resp)
		return
	}
	if out.Check == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	setUptimeCheckModel(&state, out.Check)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *uptimeCheckResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan uptimeCheckModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := r.put(ctx, &plan)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update uptime check", err.Error())
		return
	}
	setUptimeCheckModel(&plan, c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *uptimeCheckResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state uptimeCheckModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.servicePath(state.ServiceID.ValueString(), "/uptime-check"), nil, nil)
	deleteFailed(err, "uptime check", &resp.Diagnostics)
}

// ImportState takes the service id.
func (r *uptimeCheckResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !numericIDPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import id", "expected the numeric service id, got "+req.ID)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service_id"), req.ID)...)
}

func setUptimeCheckModel(m *uptimeCheckModel, c *apiUptimeCheck) {
	m.ID = idString(c.ServiceID)
	m.ServiceID = idString(c.ServiceID)
	m.PublicID = types.StringValue(c.PublicID)
	m.Enabled = types.BoolValue(c.Enabled)
	m.Path = types.StringValue(c.Path)
	m.Method = types.StringValue(c.Method)
	m.ExpectedStatus = types.Int64Value(c.ExpectedStatus)
	m.TimeoutMs = types.Int64Value(c.TimeoutMs)
	m.IntervalSeconds = types.Int64Value(c.IntervalSeconds)
	m.FailureThreshold = types.Int64Value(c.FailureThreshold)
	m.Status = types.StringValue(c.Status)
}
