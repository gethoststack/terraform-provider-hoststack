package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// providerDataFrom unpacks the configured client for a resource or data source.
// It returns nil (with no error) during validation, before Configure has run.
func providerDataFrom(raw any, diags *diag.Diagnostics) *ProviderData {
	if raw == nil {
		return nil
	}
	d, ok := raw.(*ProviderData)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("expected *ProviderData, got %T — please report this bug", raw))
		return nil
	}
	return d
}

func configureResource(req resource.ConfigureRequest, resp *resource.ConfigureResponse) *ProviderData {
	return providerDataFrom(req.ProviderData, &resp.Diagnostics)
}

func configureDataSource(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *ProviderData {
	return providerDataFrom(req.ProviderData, &resp.Diagnostics)
}

// teamPath builds an API path scoped to the provider's team:
// teamPath("/api/projects/%s/%s", id) → /api/projects/<team>/<id>. The first
// %s is always the team; the rest are path-escaped.
func (d *ProviderData) teamPath(format string, segs ...string) string {
	args := make([]any, 0, len(segs)+1)
	args = append(args, d.TeamID)
	for _, s := range segs {
		args = append(args, client.PathEscape(s))
	}
	return fmt.Sprintf(format, args...)
}

// do is client.Do with the provider's client.
func (d *ProviderData) do(ctx context.Context, method, p string, body, out any) error {
	return d.Client.Do(ctx, method, p, body, out)
}

// readFailed handles an error from a Read: a 404 means the object was deleted
// outside Terraform, so it is dropped from state and planned again.
func readFailed(ctx context.Context, err error, what string, resp *resource.ReadResponse) {
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.AddError("Failed to read "+what, err.Error())
}

// deleteFailed reports a Delete error, ignoring a 404 (already gone).
func deleteFailed(err error, what string, diags *diag.Diagnostics) {
	if err == nil || client.IsNotFound(err) {
		return
	}
	diags.AddError("Failed to delete "+what, err.Error())
}

// idString formats an API id for state.
func idString(id int64) types.String { return types.StringValue(strconv.FormatInt(id, 10)) }

// parseID turns a state/config id back into the number the API takes.
func parseID(v types.String, attr string, diags *diag.Diagnostics) int64 {
	n, err := strconv.ParseInt(v.ValueString(), 10, 64)
	if err != nil || n <= 0 {
		diags.AddAttributeError(path.Root(attr), "Invalid id",
			fmt.Sprintf("%s must be a positive numeric HostStack id, got %q", attr, v.ValueString()))
		return 0
	}
	return n
}

// known reports whether a plan/config value carries a value we should send.
func known(v attr.Value) bool { return !v.IsNull() && !v.IsUnknown() }

// optString maps an API string that may be null or empty to state.
func optString(s *string) types.String {
	if s == nil {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

// optStringEmptyNull maps a missing or empty API string to null.
func optStringEmptyNull(s *string) types.String {
	if s == nil || *s == "" {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

func optInt64(n *int64) types.Int64 {
	if n == nil {
		return types.Int64Null()
	}
	return types.Int64Value(*n)
}

func optIDString(n *int64) types.String {
	if n == nil {
		return types.StringNull()
	}
	return idString(*n)
}

// stringList converts a []string to a Terraform list of strings.
func stringList(vals []string) types.List {
	elems := make([]attr.Value, 0, len(vals))
	for _, v := range vals {
		elems = append(elems, types.StringValue(v))
	}
	return types.ListValueMust(types.StringType, elems)
}

func int64List(vals []int64) types.List {
	elems := make([]attr.Value, 0, len(vals))
	for _, v := range vals {
		elems = append(elems, types.Int64Value(v))
	}
	return types.ListValueMust(types.Int64Type, elems)
}

func stringSet(vals []string) types.Set {
	elems := make([]attr.Value, 0, len(vals))
	for _, v := range vals {
		elems = append(elems, types.StringValue(v))
	}
	return types.SetValueMust(types.StringType, elems)
}

// listStrings reads a list or set of strings from a plan value.
func listStrings(ctx context.Context, v interface {
	ElementsAs(context.Context, any, bool) diag.Diagnostics
}, diags *diag.Diagnostics) []string {
	var out []string
	diags.Append(v.ElementsAs(ctx, &out, false)...)
	return out
}

// splitImportID splits a composite import id "a/b" into exactly n parts.
func splitImportID(id string, n int, format string, diags *diag.Diagnostics) []string {
	parts := strings.Split(id, "/")
	if len(parts) != n {
		diags.AddError("Invalid import id", fmt.Sprintf("expected %s, got %q", format, id))
		return nil
	}
	for _, p := range parts {
		if p == "" {
			diags.AddError("Invalid import id", fmt.Sprintf("expected %s, got %q", format, id))
			return nil
		}
	}
	return parts
}

// importNumericID accepts a numeric id as the import id. A public id
// (prj_…, svc_…) is resolved by the caller's lookup when one is given.
func importNumericID(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, lookup func(publicID string) (int64, error)) {
	id := strings.TrimSpace(req.ID)
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		if lookup == nil {
			resp.Diagnostics.AddError("Invalid import id", fmt.Sprintf("expected a numeric id, got %q", req.ID))
			return
		}
		n, err := lookup(id)
		if err != nil {
			resp.Diagnostics.AddError("Invalid import id", err.Error())
			return
		}
		id = strconv.FormatInt(n, 10)
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// lookupPublicID finds the numeric id of the object with this public id in a
// list endpoint's answer.
func lookupPublicID[T any](ctx context.Context, d *ProviderData, listPath, publicID string, rows func(*T) []idPair) (int64, error) {
	var out T
	if err := d.do(ctx, "GET", listPath, nil, &out); err != nil {
		return 0, err
	}
	for _, r := range rows(&out) {
		if r.PublicID == publicID {
			return r.ID, nil
		}
	}
	return 0, fmt.Errorf("nothing with id %q in this team", publicID)
}

type idPair struct {
	ID       int64  `json:"id"`
	PublicID string `json:"publicId"`
}

func pathRoot(name string) path.Path { return path.Root(name) }
