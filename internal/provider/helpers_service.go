package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Helpers shared by hoststack_service and the resources that hang off a
// service (env vars, links, volumes, uptime check).

// Patterns mirroring the API's zod checks (packages/shared/src/schemas).
var (
	regexpOwnerName  = regexp.MustCompile(`^[^/\s]+/[^/\s]+$`)
	regexpHTTPS      = regexp.MustCompile(`^https://[^/@\s]+`)
	regexpGitUser    = regexp.MustCompile(`^[^\s:]+$`)
	regexpGitToken   = regexp.MustCompile(`^[\x21-\x7e]+$`)
	regexpExemptPath = regexp.MustCompile(`^/[A-Za-z0-9._~!$&()+,;=:@%/-]{0,199}\*?$`)
	regexpEnvKey     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	regexpLinkAlias  = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	regexpVolumeName = regexp.MustCompile(`^[a-z0-9-]+$`)
	// An absolute path with no empty segments ("//"); the API also refuses
	// ".." and the runtime-owned paths, with its own explanation.
	regexpAbsPath      = regexp.MustCompile(`^/(?:[^/\x00]+(?:/[^/\x00]+)*/?)?$`)
	regexpAbsPathLoose = regexp.MustCompile(`^/`)
)

// servicePath builds /api/services/<team>/<serviceID><suffix>.
func (d *ProviderData) servicePath(serviceID string, suffix string, segs ...string) string {
	all := append([]string{serviceID}, segs...)
	return d.teamPath("/api/services/%s/%s"+suffix, all...)
}

// optBool maps a nullable API boolean to state.
func optBool(b *bool) types.Bool {
	if b == nil {
		return types.BoolNull()
	}
	return types.BoolValue(*b)
}

// changed reports whether a planned value should be sent on update: it is
// known and differs from what is in state.
func changed(plan, state attr.Value) bool {
	return !plan.IsUnknown() && !plan.Equal(state)
}

// nullableString is the JSON value for an optional string an API accepts
// `null` for: null clears it.
func nullableString(v types.String) any {
	if v.IsNull() {
		return nil
	}
	return v.ValueString()
}

// nullableInt64 is the JSON value for an optional number an API accepts `null` for.
func nullableInt64(v types.Int64) any {
	if v.IsNull() {
		return nil
	}
	return v.ValueInt64()
}

// int64Set converts []int64 to a Terraform set of numbers.
func int64Set(vals []int64) types.Set {
	elems := make([]attr.Value, 0, len(vals))
	for _, v := range vals {
		elems = append(elems, types.Int64Value(v))
	}
	return types.SetValueMust(types.Int64Type, elems)
}

// setInt64s reads a set of numbers from a plan value.
func setInt64s(ctx context.Context, v types.Set, diags *diag.Diagnostics) []int64 {
	out := []int64{}
	if v.IsNull() || v.IsUnknown() {
		return out
	}
	diags.Append(v.ElementsAs(ctx, &out, false)...)
	return out
}

// setStrings reads a set of strings from a plan value, never returning nil
// (so it encodes as [] rather than null).
func setStrings(ctx context.Context, v types.Set, diags *diag.Diagnostics) []string {
	out := []string{}
	if v.IsNull() || v.IsUnknown() {
		return out
	}
	diags.Append(v.ElementsAs(ctx, &out, false)...)
	return out
}

// importServiceChild handles the "<service_id>/<child>" import ids of the
// resources that hang off a service. It sets service_id and returns the child part.
func importServiceChild(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, format string) string {
	parts := splitImportID(req.ID, 2, format, &resp.Diagnostics)
	if parts == nil {
		return ""
	}
	if _, err := strconv.ParseInt(parts[0], 10, 64); err != nil {
		resp.Diagnostics.AddError("Invalid import id", fmt.Sprintf("expected %s with a numeric service id, got %q", format, req.ID))
		return ""
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service_id"), parts[0])...)
	return parts[1]
}

// requiresReplaceIfPresenceChanges replaces the resource when an optional
// attribute goes from set to unset or back — used for the service's source
// (switching a service from an image to a repository is a new service), while
// a change of value within the same kind of source updates in place.
func requiresReplaceIfPresenceChanges(desc string) planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			if req.State.Raw.IsNull() || req.PlanValue.IsUnknown() {
				return
			}
			resp.RequiresReplace = req.StateValue.IsNull() != req.PlanValue.IsNull()
		}, desc, desc)
}

// requiresReplaceIfShrinks replaces the resource when a size goes down.
func requiresReplaceIfShrinks(desc string) planmodifier.Int64 {
	return int64planmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.Int64Request, resp *int64planmodifier.RequiresReplaceIfFuncResponse) {
			if req.StateValue.IsNull() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
				return
			}
			resp.RequiresReplace = req.PlanValue.ValueInt64() < req.StateValue.ValueInt64()
		}, desc, desc)
}

// useStateUnlessChanged keeps the prior state value of a computed attribute
// in the plan unless one of the named sibling attributes is changing, in
// which case the value is left unknown (e.g. a slug follows the name).
type useStateUnlessChanged struct{ attrs []string }

func useStateUnless(attrs ...string) planmodifier.String { return useStateUnlessChanged{attrs: attrs} }

func (m useStateUnlessChanged) Description(context.Context) string {
	return "Keeps the prior value unless a related attribute changes."
}

func (m useStateUnlessChanged) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m useStateUnlessChanged) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() || req.State.Raw.IsNull() {
		return
	}
	for _, a := range m.attrs {
		var planV, stateV attr.Value
		var pv, sv types.String
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(a), &pv)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(a), &sv)...)
		planV, stateV = pv, sv
		if planV.IsUnknown() || !planV.Equal(stateV) {
			return
		}
	}
	resp.PlanValue = req.StateValue
}
