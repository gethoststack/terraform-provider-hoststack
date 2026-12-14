package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewVerifiedDomainResource) }

var (
	_ resource.Resource                = &verifiedDomainResource{}
	_ resource.ResourceWithImportState = &verifiedDomainResource{}
)

// NewVerifiedDomainResource is the hoststack_verified_domain resource.
func NewVerifiedDomainResource() resource.Resource { return &verifiedDomainResource{} }

type verifiedDomainResource struct{ data *ProviderData }

// Mirrors VERIFIED_DOMAIN_PATTERN in packages/shared/src/schemas/verified-domain.ts.
// Lower case only: the API lower-cases the name, and a configured "Example.com"
// would then differ from state on every plan.
var verifiedDomainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

type verifiedDomainModel struct {
	ID          types.String `tfsdk:"id"`
	Domain      types.String `tfsdk:"domain"`
	Status      types.String `tfsdk:"status"`
	RecordName  types.String `tfsdk:"record_name"`
	RecordValue types.String `tfsdk:"record_value"`
	VerifiedAt  types.String `tfsdk:"verified_at"`
}

type apiVerifiedDomain struct {
	ID     string `json:"id"`
	Domain string `json:"domain"`
	Status string `json:"status"`
	Record struct {
		Type  string `json:"type"`
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"record"`
	VerifiedAt *string `json:"verifiedAt"`
}

func (r *verifiedDomainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_verified_domain"
}

func (r *verifiedDomainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A domain the team has proved it controls, by one `TXT` record at any DNS provider. " +
			"The DNS does not have to be hosted on HostStack and the domain does not have to be registered here.\n\n" +
			"Publish a `TXT` record named `record_name` with the value `record_value`. While the domain is `verified` " +
			"the proof covers the domain **and every name under it**:\n\n" +
			"* custom domains (`hoststack_domain`) the team attaches at or under it verify at once, with no record of their own;\n" +
			"* the team's SSO email domain at or under it can be verified through it;\n" +
			"* other teams cannot attach host names at or under it unless they verify it too.\n\n" +
			"A new domain is `pending`. HostStack re-checks pending domains every 5 minutes for a week, so publishing " +
			"the record is enough; Terraform does not wait for it. Keep the record published: verified domains are " +
			"re-checked daily and become `lapsed` once the record has been gone for 72 hours.\n\n" +
			"Destroying it is refused while the team's SSO email domain was verified through it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Public verified domain id (`vdm_…`).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"domain": schema.StringAttribute{
				MarkdownDescription: "The domain to prove, in lower case, such as `example.com`. It covers itself and every name under it, " +
					"so prove the registrable domain to cover all its subdomains. HostStack platform domains cannot be verified. " +
					"Changing it replaces the resource (with a new verification code).",
				Required: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(3, 253),
					stringvalidator.RegexMatches(verifiedDomainPattern, "must be a lower-case domain name such as \"example.com\", with no wildcard and no trailing dot"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`pending` until HostStack sees the record, then `verified`; `lapsed` once the record has been gone for 72 hours.",
				Computed:            true,
			},
			"record_name": schema.StringAttribute{
				MarkdownDescription: "Name of the `TXT` record to publish: `_hoststack-domain.<domain>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"record_value": schema.StringAttribute{
				MarkdownDescription: "Value of the `TXT` record: `hoststack-domain-verification=<code>`. The code belongs to this team and this resource.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"verified_at": schema.StringAttribute{
				MarkdownDescription: "When the domain was first verified (RFC 3339), or null while it never has been.",
				Computed:            true,
			},
		},
	}
}

func (r *verifiedDomainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func setVerifiedDomainModel(m *verifiedDomainModel, v *apiVerifiedDomain) {
	m.ID = types.StringValue(v.ID)
	m.Domain = types.StringValue(v.Domain)
	m.Status = types.StringValue(v.Status)
	m.RecordName = types.StringValue(v.Record.Name)
	m.RecordValue = types.StringValue(v.Record.Value)
	m.VerifiedAt = optString(v.VerifiedAt)
}

func (r *verifiedDomainResource) get(ctx context.Context, id string) (*apiVerifiedDomain, error) {
	var out struct {
		VerifiedDomain apiVerifiedDomain `json:"verifiedDomain"`
	}
	if err := r.data.do(ctx, "GET", r.data.teamPath("/api/verified-domains/%s/%s", id), nil, &out); err != nil {
		return nil, err
	}
	return &out.VerifiedDomain, nil
}

func (r *verifiedDomainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan verifiedDomainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		VerifiedDomain apiVerifiedDomain `json:"verifiedDomain"`
	}
	body := map[string]any{"domain": plan.Domain.ValueString()}
	if err := r.data.do(ctx, "POST", r.data.teamPath("/api/verified-domains/%s"), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to create verified domain", err.Error())
		return
	}
	setVerifiedDomainModel(&plan, &out.VerifiedDomain)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *verifiedDomainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state verifiedDomainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.get(ctx, state.ID.ValueString())
	if err != nil {
		readFailed(ctx, err, "verified domain", resp)
		return
	}
	setVerifiedDomainModel(&state, v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never planned: `domain` requires replacement and every other
// attribute is computed. It keeps the state as read.
func (r *verifiedDomainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state verifiedDomainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *verifiedDomainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state verifiedDomainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.teamPath("/api/verified-domains/%s/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "verified domain", &resp.Diagnostics)
}

// ImportState takes the public id:
//
//	terraform import hoststack_verified_domain.example vdm_abc123
func (r *verifiedDomainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
