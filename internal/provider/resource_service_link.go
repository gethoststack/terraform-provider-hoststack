package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewServiceLinkResource) }

var (
	_ resource.Resource                = &serviceLinkResource{}
	_ resource.ResourceWithImportState = &serviceLinkResource{}
)

// NewServiceLinkResource is the hoststack_service_link resource.
func NewServiceLinkResource() resource.Resource { return &serviceLinkResource{} }

type serviceLinkResource struct{ data *ProviderData }

type serviceLinkModel struct {
	ID           types.String `tfsdk:"id"`
	ServiceID    types.String `tfsdk:"service_id"`
	ResourceType types.String `tfsdk:"resource_type"`
	ResourceID   types.String `tfsdk:"resource_id"`
	Alias        types.String `tfsdk:"alias"`
	ResourceName types.String `tfsdk:"resource_name"`
}

type apiServiceLink struct {
	ID           int64  `json:"id"`
	ServiceID    int64  `json:"serviceId"`
	ResourceType string `json:"resourceType"`
	ResourceID   int64  `json:"resourceId"`
	Alias        string `json:"alias"`
	ResourceName string `json:"resourceName"`
}

var linkResourceTypes = []string{"database", "object_storage", "queue", "search", "email_domain"}

func (r *serviceLinkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_link"
}

func (r *serviceLinkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Links a managed resource (a database, bucket, queue, search index or email domain) to a service. " +
			"HostStack then injects its connection details as variables named after `alias` — `DATABASE_URL` for alias `DATABASE`, " +
			"`S3_ENDPOINT`, `S3_ACCESS_KEY`, … for alias `S3` — so credentials never pass through Terraform. " +
			"The variables reach the service on its **next deploy**.\n\n" +
			"A database can only be linked to a service in the same environment. Import with `<service_id>/<link_id>`.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Numeric id of the link."),
			"service_id": parentIDAttribute("Service that receives the variables. Changing it replaces the link."),
			"resource_type": schema.StringAttribute{
				MarkdownDescription: "Kind of resource: `database`, `object_storage`, `queue`, `search` or `email_domain`. Changing it replaces the link.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(linkResourceTypes...)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"resource_id": parentIDAttribute("Numeric id of the resource to link (e.g. `hoststack_database.main.id`). Changing it replaces the link."),
			"alias": schema.StringAttribute{
				MarkdownDescription: "Prefix of the injected variable names: uppercase letters, digits and underscores, starting with a letter " +
					"(up to 48 characters). Conventionally `DATABASE`, `REDIS`, `MONGO`, `S3`, `QUEUE`, `SEARCH` or `EMAIL`. " +
					"Changing it renames the variables in place on the next deploy.",
				Required: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 48),
					stringvalidator.RegexMatches(regexpLinkAlias, "must be uppercase letters, digits and underscores, starting with a letter")},
			},
			"resource_name": schema.StringAttribute{
				MarkdownDescription: "Name of the linked resource.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *serviceLinkResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *serviceLinkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serviceLinkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"resourceType": plan.ResourceType.ValueString(),
		"resourceId":   parseID(plan.ResourceID, "resource_id", &resp.Diagnostics),
		"alias":        plan.Alias.ValueString(),
	}
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		Link apiServiceLink `json:"link"`
	}
	if err := r.data.do(ctx, "POST", r.data.servicePath(plan.ServiceID.ValueString(), "/resources"), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to link resource to service", err.Error())
		return
	}
	setServiceLinkModel(&plan, out.Link)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serviceLinkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serviceLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		Links []apiServiceLink `json:"links"`
	}
	if err := r.data.do(ctx, "GET", r.data.servicePath(state.ServiceID.ValueString(), "/resources"), nil, &out); err != nil {
		readFailed(ctx, err, "service link", resp)
		return
	}
	for _, l := range out.Links {
		if idStr(l.ID) == state.ID.ValueString() {
			setServiceLinkModel(&state, l)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *serviceLinkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan serviceLinkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		Link apiServiceLink `json:"link"`
	}
	err := r.data.do(ctx, "PATCH", r.data.servicePath(plan.ServiceID.ValueString(), "/resources/%s", plan.ID.ValueString()),
		map[string]any{"alias": plan.Alias.ValueString()}, &out)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update service link", err.Error())
		return
	}
	setServiceLinkModel(&plan, out.Link)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serviceLinkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serviceLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.servicePath(state.ServiceID.ValueString(), "/resources/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "service link", &resp.Diagnostics)
}

// ImportState takes "<service_id>/<link_id>".
func (r *serviceLinkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	linkID := importServiceChild(ctx, req, resp, "<service_id>/<link_id>")
	if linkID == "" {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("id"), linkID)...)
}

func setServiceLinkModel(m *serviceLinkModel, l apiServiceLink) {
	m.ID = idString(l.ID)
	m.ServiceID = idString(l.ServiceID)
	m.ResourceType = types.StringValue(l.ResourceType)
	m.ResourceID = idString(l.ResourceID)
	m.Alias = types.StringValue(l.Alias)
	m.ResourceName = types.StringValue(l.ResourceName)
}
