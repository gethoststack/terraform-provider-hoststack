package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewDomainResource) }

var (
	_ resource.Resource                   = &domainResource{}
	_ resource.ResourceWithImportState    = &domainResource{}
	_ resource.ResourceWithValidateConfig = &domainResource{}
)

// NewDomainResource is the hoststack_domain resource.
func NewDomainResource() resource.Resource { return &domainResource{} }

type domainResource struct{ data *ProviderData }

// Mirrors packages/shared/src/schemas/domain.ts.
var (
	domainPattern      = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}$`)
	pathPrefixPattern  = regexp.MustCompile(`^/[A-Za-z0-9._~%!$&'()+,;=:@/-]+$`)
	httpURLPattern     = regexp.MustCompile(`(?i)^https?://\S+$`)
	trailingSlashModes = []string{"keep", "strip"}
)

type domainModel struct {
	ID                     types.String `tfsdk:"id"`
	PublicID               types.String `tfsdk:"public_id"`
	ServiceID              types.String `tfsdk:"service_id"`
	Domain                 types.String `tfsdk:"domain"`
	PathPrefix             types.String `tfsdk:"path_prefix"`
	BehindProxy            types.Bool   `tfsdk:"behind_proxy"`
	SSLEnabled             types.Bool   `tfsdk:"ssl_enabled"`
	RedirectTo             types.String `tfsdk:"redirect_to"`
	TrailingSlash          types.String `tfsdk:"trailing_slash"`
	IsPrimary              types.Bool   `tfsdk:"is_primary"`
	Status                 types.String `tfsdk:"status"`
	CertStatus             types.String `tfsdk:"cert_status"`
	CertError              types.String `tfsdk:"cert_error"`
	VerificationToken      types.String `tfsdk:"verification_token"`
	VerificationRecordName types.String `tfsdk:"verification_record_name"`
}

type apiDomain struct {
	ID                int64   `json:"id"`
	PublicID          string  `json:"publicId"`
	ServiceID         int64   `json:"serviceId"`
	Domain            string  `json:"domain"`
	Status            string  `json:"status"`
	IsPrimary         bool    `json:"isPrimary"`
	SSLEnabled        bool    `json:"sslEnabled"`
	BehindProxy       bool    `json:"behindProxy"`
	CertStatus        string  `json:"certStatus"`
	CertError         *string `json:"certError"`
	VerificationToken *string `json:"verificationToken"`
	RedirectTo        *string `json:"redirectTo"`
	TrailingSlash     string  `json:"trailingSlash"`
	PathPrefix        *string `json:"pathPrefix"`
}

func (r *domainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (r *domainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A custom domain attached to a service.\n\n" +
			"A new domain is `pending` until HostStack sees that you control it. Prove it with **one** DNS record:\n\n" +
			"* a `CNAME` from `domain` to the service's `.hoststack.page` address, or\n" +
			"* a `TXT` record named `verification_record_name` whose value is `verification_token` " +
			"(the only option for a domain served through your own CDN, `behind_proxy = true`).\n\n" +
			"If the zone is hosted on HostStack (`hoststack_dns_zone`), the record is created for you. " +
			"Once verified the domain becomes `active` and, with `ssl_enabled`, gets a Let's Encrypt certificate " +
			"(`cert_status`). Terraform does not wait for either: they depend on DNS outside its control.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Numeric domain id."),
			"public_id":  publicIDAttribute("Public domain id (`dom_…`)."),
			"service_id": parentIDAttribute("Service that answers for this domain. Changing it replaces the domain (and issues a new verification token)."),
			"domain": schema.StringAttribute{
				MarkdownDescription: "Host name, such as `example.com` or `www.example.com` (up to 253 characters). Wildcards are not supported. Changing it replaces the domain.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 253),
					stringvalidator.RegexMatches(domainPattern, "must be a host name such as example.com or api.example.com (no wildcards, no trailing dot)"),
					stringvalidator.RegexMatches(regexp.MustCompile(`^[^A-Z]*$`), "must be lower-case (host names are stored lower-case)"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"path_prefix": schema.StringAttribute{
				MarkdownDescription: "Only route requests under this path to the service, such as `/api`, so several services can " +
					"share one host name. Must start with `/` and name at least one segment; no wildcards. Unset routes the " +
					"whole host name. Changing it replaces the domain.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(255),
					stringvalidator.RegexMatches(pathPrefixPattern, "must look like \"/api\": start with /, contain at least one path segment, and use URL-safe characters only"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"behind_proxy": schema.BoolAttribute{
				MarkdownDescription: "Visitors reach this name through your own CDN or reverse proxy, which holds the certificate. " +
					"HostStack then requests no certificate for it, and `ssl_enabled` must be `false`. Defaults to `false`. Changed in place.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"ssl_enabled": schema.BoolAttribute{
				MarkdownDescription: "Issue and serve a Let's Encrypt certificate, and redirect http to https. Defaults to `true`, " +
					"or `false` when `behind_proxy` is set (it cannot be `true` then). Changed in place.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{sslDefaultModifier{}},
			},
			"redirect_to": schema.StringAttribute{
				MarkdownDescription: "Answer every request with a redirect to this `http://` or `https://` URL instead of serving " +
					"the service (for example `www.example.com` → `https://example.com`). Up to 2000 characters. Changed in place.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(2000),
					stringvalidator.RegexMatches(httpURLPattern, "must be a URL starting with http:// or https://"),
				},
			},
			"trailing_slash": schema.StringAttribute{
				MarkdownDescription: "What the redirects HostStack answers itself (`redirect_to`, and http → https) do with a " +
					"trailing slash: `keep` (default) passes the path through, `strip` removes it in the same hop. Requests to " +
					"the service are never rewritten. Changed in place.",
				Optional:   true,
				Computed:   true,
				Default:    stringdefault.StaticString("keep"),
				Validators: []validator.String{stringvalidator.OneOf(trailingSlashModes...)},
			},
			"is_primary": schema.BoolAttribute{
				MarkdownDescription: "Make this the service's primary domain, the one its links point to. Setting it on one " +
					"domain clears it on the service's others. Unset leaves it as it is. Changed in place.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`pending` until DNS proves you control the domain, then `active`.",
				Computed:            true,
			},
			"cert_status": schema.StringAttribute{
				MarkdownDescription: "Certificate state: `none` (not verified yet), `pending`, `issued`, `failed` (see `cert_error`; still retried) or `disabled` (`ssl_enabled` is off).",
				Computed:            true,
			},
			"cert_error": schema.StringAttribute{
				MarkdownDescription: "Why the last certificate attempt failed, when it did.",
				Computed:            true,
			},
			"verification_token": schema.StringAttribute{
				MarkdownDescription: "Value of the `TXT` record that proves you control the domain.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"verification_record_name": schema.StringAttribute{
				MarkdownDescription: "Name of that `TXT` record: `_hoststack-verify.<domain>`. (A domain that is not a CNAME may also carry it on the name itself.)",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// sslDefaultModifier gives ssl_enabled its default — the opposite of
// behind_proxy — when the configuration leaves it out.
type sslDefaultModifier struct{}

func (sslDefaultModifier) Description(context.Context) string {
	return "defaults to true, or false when behind_proxy is true"
}
func (m sslDefaultModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (sslDefaultModifier) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if !req.ConfigValue.IsNull() {
		return
	}
	var proxy types.Bool
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("behind_proxy"), &proxy)...)
	if proxy.IsUnknown() {
		return
	}
	resp.PlanValue = types.BoolValue(!proxy.ValueBool())
}

func (r *domainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *domainResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg domainModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.BehindProxy.ValueBool() && cfg.SSLEnabled.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("ssl_enabled"), "ssl_enabled conflicts with behind_proxy",
			"A domain served through your own CDN or proxy gets its certificate from that CDN, so HostStack cannot issue one. "+
				"Remove ssl_enabled (or set it to false), or set behind_proxy = false.")
	}
}

func (r *domainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	serviceID := parseID(plan.ServiceID, "service_id", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"domain":      plan.Domain.ValueString(),
		"serviceId":   serviceID,
		"behindProxy": plan.BehindProxy.ValueBool(),
	}
	if known(plan.PathPrefix) {
		body["pathPrefix"] = plan.PathPrefix.ValueString()
	}
	var out struct {
		Domain apiDomain `json:"domain"`
	}
	if err := r.data.do(ctx, "POST", r.data.teamPath("/api/domains/%s"), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to create domain", err.Error())
		return
	}
	created := out.Domain
	plan.ID = idString(created.ID)

	// The create call takes only the routing; everything else is a PATCH.
	patch := domainPatch(plan, &created)
	if len(patch) > 0 {
		if err := r.data.do(ctx, "PATCH", r.data.teamPath("/api/domains/%s/%s", plan.ID.ValueString()), patch, nil); err != nil {
			resp.Diagnostics.AddError("Failed to configure domain", err.Error())
			r.read(ctx, &plan, &diag.Diagnostics{})
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			return
		}
	}
	r.read(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// domainPatch is the PATCH body that moves `current` to `plan`; nil current
// sends every settable field.
func domainPatch(plan domainModel, current *apiDomain) map[string]any {
	patch := map[string]any{}
	if known(plan.BehindProxy) && (current == nil || plan.BehindProxy.ValueBool() != current.BehindProxy) {
		patch["behindProxy"] = plan.BehindProxy.ValueBool()
	}
	if known(plan.SSLEnabled) && (current == nil || plan.SSLEnabled.ValueBool() != current.SSLEnabled) {
		patch["sslEnabled"] = plan.SSLEnabled.ValueBool()
	}
	if known(plan.IsPrimary) && (current == nil || plan.IsPrimary.ValueBool() != current.IsPrimary) {
		patch["isPrimary"] = plan.IsPrimary.ValueBool()
	}
	if known(plan.TrailingSlash) && (current == nil || plan.TrailingSlash.ValueString() != current.TrailingSlash) {
		patch["trailingSlash"] = plan.TrailingSlash.ValueString()
	}
	var currentRedirect string
	if current != nil && current.RedirectTo != nil {
		currentRedirect = *current.RedirectTo
	}
	switch {
	case known(plan.RedirectTo) && plan.RedirectTo.ValueString() != currentRedirect:
		patch["redirectTo"] = plan.RedirectTo.ValueString()
	case plan.RedirectTo.IsNull() && currentRedirect != "":
		patch["redirectTo"] = nil
	}
	return patch
}

func (r *domainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.load(ctx, &state); err != nil {
		readFailed(ctx, err, "domain", resp)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *domainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	current, err := r.get(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to read domain", err.Error())
		return
	}
	if patch := domainPatch(plan, current); len(patch) > 0 {
		if err := r.data.do(ctx, "PATCH", r.data.teamPath("/api/domains/%s/%s", state.ID.ValueString()), patch, nil); err != nil {
			resp.Diagnostics.AddError("Failed to update domain", err.Error())
			return
		}
	}
	r.read(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *domainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.teamPath("/api/domains/%s/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "domain", &resp.Diagnostics)
}

// ImportState takes the numeric id or the public id (`dom_…`).
func (r *domainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importNumericID(ctx, req, resp, func(publicID string) (int64, error) {
		return lookupPublicID(ctx, r.data, r.data.teamPath("/api/domains/%s"), publicID,
			func(o *struct {
				Domains []idPair `json:"domains"`
			}) []idPair {
				return o.Domains
			})
	})
}

func (r *domainResource) get(ctx context.Context, id string) (*apiDomain, error) {
	var out struct {
		Domain apiDomain `json:"domain"`
	}
	if err := r.data.do(ctx, "GET", r.data.teamPath("/api/domains/%s/%s", id), nil, &out); err != nil {
		return nil, err
	}
	return &out.Domain, nil
}

func (r *domainResource) read(ctx context.Context, m *domainModel, diags *diag.Diagnostics) {
	if err := r.load(ctx, m); err != nil {
		diags.AddError("Failed to read domain", err.Error())
	}
}

func (r *domainResource) load(ctx context.Context, m *domainModel) error {
	d, err := r.get(ctx, m.ID.ValueString())
	if err != nil {
		return err
	}
	m.ID = idString(d.ID)
	m.PublicID = types.StringValue(d.PublicID)
	m.ServiceID = idString(d.ServiceID)
	m.Domain = types.StringValue(d.Domain)
	m.PathPrefix = optStringEmptyNull(d.PathPrefix)
	m.BehindProxy = types.BoolValue(d.BehindProxy)
	m.SSLEnabled = types.BoolValue(d.SSLEnabled)
	m.RedirectTo = optStringEmptyNull(d.RedirectTo)
	m.TrailingSlash = types.StringValue(d.TrailingSlash)
	m.IsPrimary = types.BoolValue(d.IsPrimary)
	m.Status = types.StringValue(d.Status)
	m.CertStatus = types.StringValue(d.CertStatus)
	m.CertError = optStringEmptyNull(d.CertError)
	m.VerificationToken = optStringEmptyNull(d.VerificationToken)
	m.VerificationRecordName = types.StringValue("_hoststack-verify." + d.Domain)
	return nil
}
