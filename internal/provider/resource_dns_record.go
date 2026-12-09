package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewDNSRecordResource) }

var (
	_ resource.Resource                   = &dnsRecordResource{}
	_ resource.ResourceWithImportState    = &dnsRecordResource{}
	_ resource.ResourceWithValidateConfig = &dnsRecordResource{}
)

// NewDNSRecordResource is the hoststack_dns_record resource.
func NewDNSRecordResource() resource.Resource { return &dnsRecordResource{} }

type dnsRecordResource struct{ data *ProviderData }

// Mirrors upsertDnsRecordSchema in packages/shared/src/schemas/dns.ts.
var (
	dnsRecordTypes       = []string{"A", "AAAA", "CNAME", "MX", "TXT", "NS", "SRV", "CAA", "ALIAS"}
	dnsRecordNamePattern = regexp.MustCompile(`(?i)^(@|(\*|[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?)(\.[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?)*)$`)
)

type dnsRecordModel struct {
	ID       types.String `tfsdk:"id"`
	ZoneID   types.String `tfsdk:"zone_id"`
	Type     types.String `tfsdk:"type"`
	Name     types.String `tfsdk:"name"`
	Value    types.String `tfsdk:"value"`
	TTL      types.Int64  `tfsdk:"ttl"`
	Priority types.Int64  `tfsdk:"priority"`
	Comment  types.String `tfsdk:"comment"`
	FQDN     types.String `tfsdk:"fqdn"`
	Status   types.String `tfsdk:"status"`
}

type apiDNSRecord struct {
	PublicID      string  `json:"publicId"`
	Type          string  `json:"type"`
	Name          string  `json:"name"`
	Value         string  `json:"value"`
	TTL           int64   `json:"ttl"`
	Priority      *int64  `json:"priority"`
	Comment       *string `json:"comment"`
	Status        string  `json:"status"`
	LastSyncError *string `json:"lastSyncError"`
}

func (r *dnsRecordResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dns_record"
}

func (r *dnsRecordResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "One DNS record in a `hoststack_dns_zone`. Several records with the same `name` and `type` " +
			"(two `A` records, a set of `MX` hosts) are separate resources that together form one record set.\n\n" +
			"A record set has a single TTL (RFC 2181), so records sharing a `name` and `type` must agree on `ttl`; " +
			"applying a different one changes it for the whole set.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Public record id (`dnr_…`).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"zone_id": schema.StringAttribute{
				MarkdownDescription: "`id` of the `hoststack_dns_zone` (`dnz_…`). Changing it replaces the record.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^dnz_[a-z0-9]+$`), "must be a DNS zone id (dnz_…), the id of a hoststack_dns_zone")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "Record type: one of " + oneOfList(dnsRecordTypes) + ". `ALIAS` points the zone apex at a host name, where `CNAME` is not allowed. Changed in place.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(dnsRecordTypes...)},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name relative to the zone: `@` for the apex, `www`, `_dmarc`, or `*` / `*.dev` for a wildcard " +
					"(only as the leftmost label). A full name inside the zone (`www.example.com`) is accepted too. Changed in place.",
				Required: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 253),
					stringvalidator.RegexMatches(dnsRecordNamePattern, "use letters, digits, hyphens, underscores, dots, @ for the zone apex, or * as the leftmost label"),
				},
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "Record data (1–2000 characters): an address for `A`/`AAAA`, a host name for `CNAME`/`MX`/`NS`/`ALIAS`, " +
					"the text for `TXT`, `weight port target` for `SRV`, `flags tag value` for `CAA`. Changed in place.",
				Required:   true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 2000)},
			},
			"ttl": schema.Int64Attribute{
				MarkdownDescription: "Time to live in seconds (60–86400). Defaults to `3600`. Changed in place, for the whole record set.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(3600),
				Validators:          []validator.Int64{int64validator.Between(60, 86400)},
			},
			"priority": schema.Int64Attribute{
				MarkdownDescription: "Priority (0–65535). Required for `MX` and `SRV`, ignored by other types. Changed in place.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(0, 65535)},
			},
			"comment": schema.StringAttribute{
				MarkdownDescription: "Note shown next to the record in the dashboard (up to 500 characters). Not published in DNS.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 500)},
			},
			"fqdn": schema.StringAttribute{
				MarkdownDescription: "Fully qualified name of the record, such as `www.example.com`.",
				Computed:            true,
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`active` once the nameservers serve the record; `syncing` while it is being pushed; `failed` if the push failed (it is retried).",
				Computed:            true,
			},
		},
	}
}

func (r *dnsRecordResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *dnsRecordResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg dnsRecordModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || !known(cfg.Type) {
		return
	}
	t := cfg.Type.ValueString()
	if (t == "MX" || t == "SRV") && cfg.Priority.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("priority"), "Missing priority", fmt.Sprintf("priority is required for %s records.", t))
	}
	if t == "CNAME" && known(cfg.Name) && cfg.Name.ValueString() == "@" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "CNAME at the zone apex",
			"CNAME records cannot exist at the zone apex (RFC 1034). Use type = \"ALIAS\" instead.")
	}
}

func recordBody(m dnsRecordModel) map[string]any {
	body := map[string]any{
		"type":  m.Type.ValueString(),
		"name":  m.Name.ValueString(),
		"value": m.Value.ValueString(),
		"ttl":   m.TTL.ValueInt64(),
	}
	if known(m.Priority) {
		body["priority"] = m.Priority.ValueInt64()
	}
	if known(m.Comment) {
		body["comment"] = m.Comment.ValueString()
	}
	return body
}

func (r *dnsRecordResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dnsRecordModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	zone := plan.ZoneID.ValueString()
	// The API answers a create of an exact duplicate (same type, name and
	// value) with the existing record instead of an error. Two resources would
	// then share one record, and destroying either would delete it for both —
	// so refuse here and point at import instead.
	if existing, err := r.findDuplicate(ctx, plan); err != nil {
		resp.Diagnostics.AddError("Failed to list the zone's DNS records", err.Error())
		return
	} else if existing != "" {
		resp.Diagnostics.AddError("DNS record already exists",
			fmt.Sprintf("The zone already has this %s record (%s). Manage it from Terraform by importing it:\n\n"+
				"  terraform import <address of this resource> %s/%s",
				plan.Type.ValueString(), existing, zone, existing))
		return
	}
	var out struct {
		Record apiDNSRecord `json:"record"`
	}
	if err := r.data.do(ctx, "POST", r.data.teamPath("/api/dns-zones/%s/%s/records", zone), recordBody(plan), &out); err != nil {
		resp.Diagnostics.AddError("Failed to create DNS record", err.Error())
		return
	}
	plan.ID = types.StringValue(out.Record.PublicID)
	// A new record adopts the TTL of an existing record set; apply the
	// configured one to the set, which is what the configuration asks for.
	if out.Record.TTL != plan.TTL.ValueInt64() {
		resp.Diagnostics.AddAttributeWarning(path.Root("ttl"), "TTL changed for the whole record set",
			fmt.Sprintf("Other %s records named %q had TTL %d; records of one name and type share a TTL, so it is now %d for all of them.",
				plan.Type.ValueString(), plan.Name.ValueString(), out.Record.TTL, plan.TTL.ValueInt64()))
		if err := r.put(ctx, plan); err != nil {
			resp.Diagnostics.AddError("Failed to set DNS record TTL", err.Error())
			r.read(ctx, &plan, &diag.Diagnostics{})
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			return
		}
	}
	r.read(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dnsRecordResource) put(ctx context.Context, m dnsRecordModel) error {
	return r.data.do(ctx, "PUT", r.data.teamPath("/api/dns-zones/%s/%s/records/%s", m.ZoneID.ValueString(), m.ID.ValueString()), recordBody(m), nil)
}

func (r *dnsRecordResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dnsRecordModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.load(ctx, &state); err != nil {
		readFailed(ctx, err, "DNS record", resp)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dnsRecordResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state dnsRecordModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	if err := r.put(ctx, plan); err != nil {
		resp.Diagnostics.AddError("Failed to update DNS record", err.Error())
		return
	}
	r.read(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dnsRecordResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dnsRecordModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.teamPath("/api/dns-zones/%s/%s/records/%s", state.ZoneID.ValueString(), state.ID.ValueString()), nil, nil)
	deleteFailed(err, "DNS record", &resp.Diagnostics)
}

// ImportState takes "<zone_id>/<record_id>", both public ids:
//
//	terraform import hoststack_dns_record.www dnz_abc123/dnr_def456
func (r *dnsRecordResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := splitImportID(req.ID, 2, "<zone_id>/<record_id> (dnz_…/dnr_…)", &resp.Diagnostics)
	if parts == nil {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("zone_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("id"), parts[1])...)
}

func (r *dnsRecordResource) read(ctx context.Context, m *dnsRecordModel, diags *diag.Diagnostics) {
	if err := r.load(ctx, m); err != nil {
		diags.AddError("Failed to read DNS record", err.Error())
	}
}

// load finds the record in its zone's record list (the API has no GET for a
// single record). A record missing from the list is reported as a 404.
func (r *dnsRecordResource) load(ctx context.Context, m *dnsRecordModel) error {
	zone, err := getDNSZone(ctx, r.data, m.ZoneID.ValueString())
	if err != nil {
		return err
	}
	var out struct {
		Records []apiDNSRecord `json:"records"`
	}
	if err := r.data.do(ctx, "GET", r.data.teamPath("/api/dns-zones/%s/%s/records", m.ZoneID.ValueString()), nil, &out); err != nil {
		return err
	}
	for i := range out.Records {
		if out.Records[i].PublicID == m.ID.ValueString() {
			setDNSRecordModel(m, &out.Records[i], zone.DomainName)
			return nil
		}
	}
	return notFound("DNS record " + m.ID.ValueString())
}

func setDNSRecordModel(m *dnsRecordModel, rec *apiDNSRecord, zoneDomain string) {
	m.ID = types.StringValue(rec.PublicID)
	m.Type = types.StringValue(rec.Type)
	// The API stores names relative to the zone, lower-cased. Keep the
	// configuration's spelling when it means the same name.
	if !(known(m.Name) && normalizeRecordName(m.Name.ValueString(), zoneDomain) == rec.Name) {
		m.Name = types.StringValue(rec.Name)
	}
	if !(known(m.Value) && strings.TrimSpace(m.Value.ValueString()) == rec.Value) {
		m.Value = types.StringValue(rec.Value)
	}
	m.TTL = types.Int64Value(rec.TTL)
	m.Priority = optInt64(rec.Priority)
	m.Comment = optStringEmptyNull(rec.Comment)
	m.Status = types.StringValue(rec.Status)
	if rec.Name == "@" {
		m.FQDN = types.StringValue(zoneDomain)
	} else {
		m.FQDN = types.StringValue(rec.Name + "." + zoneDomain)
	}
}

// normalizeRecordName is the API's normalizeRecordName (dns.service.ts).
func normalizeRecordName(raw, zoneDomain string) string {
	n := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	zone := strings.ToLower(zoneDomain)
	if n == "" || n == "@" || n == zone {
		return "@"
	}
	if label, ok := strings.CutSuffix(n, "."+zone); ok {
		if label == "" {
			return "@"
		}
		return label
	}
	return n
}

// findDuplicate returns the public id of an active record in the zone with
// the planned type, name and value, or "" when there is none.
func (r *dnsRecordResource) findDuplicate(ctx context.Context, plan dnsRecordModel) (string, error) {
	zone, err := getDNSZone(ctx, r.data, plan.ZoneID.ValueString())
	if err != nil {
		return "", err
	}
	var out struct {
		Records []apiDNSRecord `json:"records"`
	}
	if err := r.data.do(ctx, "GET", r.data.teamPath("/api/dns-zones/%s/%s/records", plan.ZoneID.ValueString()), nil, &out); err != nil {
		return "", err
	}
	name := normalizeRecordName(plan.Name.ValueString(), zone.DomainName)
	value := strings.TrimSpace(plan.Value.ValueString())
	for _, rec := range out.Records {
		if rec.Status == "active" && strings.EqualFold(rec.Type, plan.Type.ValueString()) && rec.Name == name && rec.Value == value {
			return rec.PublicID, nil
		}
	}
	return "", nil
}
