package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewDNSZoneResource) }

var (
	_ resource.Resource                = &dnsZoneResource{}
	_ resource.ResourceWithImportState = &dnsZoneResource{}
)

// NewDNSZoneResource is the hoststack_dns_zone resource.
func NewDNSZoneResource() resource.Resource { return &dnsZoneResource{} }

type dnsZoneResource struct{ data *ProviderData }

// claimZoneSchema in packages/shared/src/schemas/dns.ts (the API lower-cases
// the domain, so the provider insists on lower case to keep state stable).
var zoneDomainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

type dnsZoneModel struct {
	ID               types.String `tfsdk:"id"`
	Domain           types.String `tfsdk:"domain"`
	Nameservers      types.List   `tfsdk:"nameservers"`
	Status           types.String `tfsdk:"status"`
	DelegationStatus types.String `tfsdk:"delegation_status"`
}

type apiDNSZone struct {
	ID               int64    `json:"id"`
	PublicID         string   `json:"publicId"`
	DomainName       string   `json:"domainName"`
	NSRecords        []string `json:"nsRecords"`
	Status           string   `json:"status"`
	DelegationStatus string   `json:"delegationStatus"`
}

func getDNSZone(ctx context.Context, d *ProviderData, publicID string) (*apiDNSZone, error) {
	var out struct {
		Zone apiDNSZone `json:"zone"`
	}
	if err := d.do(ctx, "GET", d.teamPath("/api/dns-zones/%s/%s", publicID), nil, &out); err != nil {
		return nil, err
	}
	return &out.Zone, nil
}

func (r *dnsZoneResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dns_zone"
}

func (r *dnsZoneResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A DNS zone hosted on HostStack's nameservers. Add records with `hoststack_dns_record`.\n\n" +
			"HostStack only hosts a zone for a domain you control. That is proven by any one of: the domain was registered " +
			"through HostStack; its nameservers already point at HostStack; or a `TXT` record " +
			"`hoststack-verify=…` is published at the domain at your current DNS provider. When none holds yet, creating " +
			"the zone fails with the exact `TXT` record to publish — add it, then apply again.\n\n" +
			"After creating the zone, set the domain's nameservers at your registrar to `nameservers`; " +
			"`delegation_status` turns `delegated` once the registry publishes them.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Public zone id (`dnz_…`). DNS zones are addressed by this id in the API, and `hoststack_dns_record.zone_id` takes it.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"domain": schema.StringAttribute{
				MarkdownDescription: "Domain the zone is authoritative for, in lower case, such as `example.com`. Changing it replaces the zone and all its records.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(253),
					stringvalidator.RegexMatches(zoneDomainPattern, "must be a lower-case domain name such as example.com"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"nameservers": schema.ListAttribute{
				MarkdownDescription: "HostStack nameservers to set at the domain's registrar.",
				Computed:            true,
				ElementType:         types.StringType,
				PlanModifiers:       []planmodifier.List{listplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Zone status on the nameservers: `syncing`, `active` or `failed`.",
				Computed:            true,
			},
			"delegation_status": schema.StringAttribute{
				MarkdownDescription: "What the registry publishes for the domain, checked hourly: `delegated` (our nameservers), `foreign` (someone else's) or `unknown`.",
				Computed:            true,
			},
		},
	}
}

func (r *dnsZoneResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *dnsZoneResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dnsZoneModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	domain := plan.Domain.ValueString()
	var out struct {
		Zone apiDNSZone `json:"zone"`
	}
	err := r.data.do(ctx, "POST", r.data.teamPath("/api/dns-zones/%s"), map[string]any{"domain": domain}, &out)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create DNS zone", err.Error()+r.claimHint(ctx, err, domain))
		return
	}
	setDNSZoneModel(&plan, &out.Zone)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// claimHint turns the API's "prove control first" refusal into the record
// to publish. The refusal's text says "the TXT record below", but the record
// itself is a separate field the error message cannot carry.
func (r *dnsZoneResource) claimHint(ctx context.Context, err error, domain string) string {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		return ""
	}
	var out struct {
		Challenge struct {
			Name  string `json:"name"`
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"challenge"`
	}
	p := r.data.teamPath("/api/dns-zones/%s/claim-challenge") + "?domain=" + url.QueryEscape(domain)
	if r.data.do(ctx, "GET", p, nil, &out) != nil || out.Challenge.Value == "" {
		return ""
	}
	return fmt.Sprintf("\n\nPublish this record at the domain's current DNS provider, then apply again:\n\n  %s  %s  %q",
		out.Challenge.Name, out.Challenge.Type, out.Challenge.Value)
}

func (r *dnsZoneResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dnsZoneModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	zone, err := getDNSZone(ctx, r.data, state.ID.ValueString())
	if err != nil {
		readFailed(ctx, err, "DNS zone", resp)
		return
	}
	setDNSZoneModel(&state, zone)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update never runs: domain is the only configurable attribute and it
// replaces the zone.
func (r *dnsZoneResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan dnsZoneModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dnsZoneResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dnsZoneModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.teamPath("/api/dns-zones/%s/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "DNS zone", &resp.Diagnostics)
}

// ImportState takes the zone's public id (`dnz_…`) or its domain name:
//
//	terraform import hoststack_dns_zone.example dnz_abc123
//	terraform import hoststack_dns_zone.example example.com
func (r *dnsZoneResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := strings.TrimSpace(req.ID)
	if !strings.HasPrefix(id, "dnz_") {
		var out struct {
			Zones []apiDNSZone `json:"zones"`
		}
		if err := r.data.do(ctx, "GET", r.data.teamPath("/api/dns-zones/%s"), nil, &out); err != nil {
			resp.Diagnostics.AddError("Failed to list DNS zones", err.Error())
			return
		}
		found := ""
		for _, z := range out.Zones {
			if strings.EqualFold(z.DomainName, strings.TrimSuffix(id, ".")) {
				found = z.PublicID
			}
		}
		if found == "" {
			resp.Diagnostics.AddError("Invalid import id", fmt.Sprintf("no DNS zone %q in this team; import by zone id (dnz_…) or domain name", req.ID))
			return
		}
		id = found
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("id"), id)...)
}

func setDNSZoneModel(m *dnsZoneModel, z *apiDNSZone) {
	m.ID = types.StringValue(z.PublicID)
	m.Domain = types.StringValue(z.DomainName)
	m.Nameservers = stringList(z.NSRecords)
	m.Status = types.StringValue(z.Status)
	m.DelegationStatus = types.StringValue(z.DelegationStatus)
}
