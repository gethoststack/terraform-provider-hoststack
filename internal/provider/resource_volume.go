package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewVolumeResource) }

var (
	_ resource.Resource                = &volumeResource{}
	_ resource.ResourceWithImportState = &volumeResource{}
)

// NewVolumeResource is the hoststack_volume resource.
func NewVolumeResource() resource.Resource { return &volumeResource{} }

type volumeResource struct{ data *ProviderData }

type volumeModel struct {
	ID            types.String `tfsdk:"id"`
	PublicID      types.String `tfsdk:"public_id"`
	ServiceID     types.String `tfsdk:"service_id"`
	Name          types.String `tfsdk:"name"`
	MountPath     types.String `tfsdk:"mount_path"`
	SizeGB        types.Int64  `tfsdk:"size_gb"`
	BackupEnabled types.Bool   `tfsdk:"backup_enabled"`
	BlockBacked   types.Bool   `tfsdk:"block_backed"`
	Status        types.String `tfsdk:"status"`
}

type apiVolume struct {
	ID            int64  `json:"id"`
	PublicID      string `json:"publicId"`
	ServiceID     int64  `json:"serviceId"`
	Name          string `json:"name"`
	MountPath     string `json:"mountPath"`
	SizeGB        int64  `json:"sizeGb"`
	BackupEnabled bool   `json:"backupEnabled"`
	BlockBacked   bool   `json:"blockBacked"`
	Status        string `json:"status"`
}

// Block volume bounds (HETZNER_BLOCK_VOLUME_MIN_GB / _MAX_GB).
const (
	volumeMinGB = 10
	volumeMaxGB = 10240
)

func (r *volumeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume"
}

func (r *volumeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A persistent disk mounted into a service's containers, which keeps its contents across deploys. " +
			"On HostStack hardware a new volume is replicated block storage, created on the service's next deploy " +
			"(`status` is `pending` until then); on a bring-your-own machine it lives on that machine's disk.\n\n" +
			"Volumes are billed per GB-month, so the team needs a payment method. Import with `<service_id>/<volume_id>`.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Numeric volume id."),
			"public_id":  publicIDAttribute("Public volume id (`vol_…`)."),
			"service_id": parentIDAttribute("Service the volume is mounted into. Changing it replaces the volume (and its data)."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Volume name: lowercase letters, digits and hyphens (up to 64 characters). Changing it replaces the volume (and its data).",
				Required:            true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 64),
					stringvalidator.RegexMatches(regexpVolumeName, "must be lowercase letters, digits and hyphens")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"mount_path": schema.StringAttribute{
				MarkdownDescription: "Absolute path inside the container, e.g. `/var/lib/app` or `/app/data`. `/`, `/tmp`, `/var/tmp`, " +
					"`/proc`, `/sys`, `/dev` and `/etc` are refused (they cannot hold a volume). Changes apply on the next deploy.",
				Required: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 500),
					stringvalidator.RegexMatches(regexpAbsPath, "must be an absolute path without `..` or empty segments")},
			},
			"size_gb": schema.Int64Attribute{
				MarkdownDescription: "Size in GB (10–10240). Defaults to `10`. A volume can grow in place; asking for a smaller size **replaces** " +
					"the volume, which loses its data.",
				Optional:      true,
				Computed:      true,
				Default:       int64default.StaticInt64(volumeMinGB),
				Validators:    []validator.Int64{int64validator.Between(volumeMinGB, volumeMaxGB)},
				PlanModifiers: []planmodifier.Int64{requiresReplaceIfShrinks("Volumes can only grow; a smaller size replaces the volume.")},
			},
			"backup_enabled": schema.BoolAttribute{
				MarkdownDescription: "Nightly off-site backups. When not given, HostStack decides: on for block storage and bring-your-own machines, " +
					"off for a legacy host-local volume.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"block_backed": schema.BoolAttribute{
				MarkdownDescription: "Whether the volume is replicated block storage (as opposed to a disk on one host).",
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`active`, or `pending` until a block volume is created on the service's next deploy.",
				Computed:            true,
			},
		},
	}
}

func (r *volumeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *volumeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"name":      plan.Name.ValueString(),
		"mountPath": plan.MountPath.ValueString(),
		"sizeGb":    plan.SizeGB.ValueInt64(),
	}
	var out struct {
		Volume apiVolume `json:"volume"`
	}
	svc := plan.ServiceID.ValueString()
	if err := createVolumeWhenPathFree(ctx, func() error {
		return r.data.do(ctx, "POST", r.data.servicePath(svc, "/volumes"), body, &out)
	}, volumeRemovalWait, 5*time.Second); err != nil {
		resp.Diagnostics.AddError("Failed to create volume", err.Error())
		return
	}
	// The create call has no backup switch; set it right after when the
	// configuration asks for something other than the default.
	if known(plan.BackupEnabled) && plan.BackupEnabled.ValueBool() != out.Volume.BackupEnabled {
		vol, err := r.patch(ctx, svc, idStr(out.Volume.ID), map[string]any{"backupEnabled": plan.BackupEnabled.ValueBool()})
		if err != nil {
			setVolumeModel(&plan, out.Volume)
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			resp.Diagnostics.AddError("Failed to set backup_enabled on the new volume", err.Error())
			return
		}
		out.Volume = *vol
	}
	setVolumeModel(&plan, out.Volume)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *volumeResource) patch(ctx context.Context, svc, id string, body map[string]any) (*apiVolume, error) {
	var out struct {
		Volume apiVolume `json:"volume"`
	}
	if err := r.data.do(ctx, "PATCH", r.data.servicePath(svc, "/volumes/%s", id), body, &out); err != nil {
		return nil, err
	}
	return &out.Volume, nil
}

func (r *volumeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		Volumes []apiVolume `json:"volumes"`
	}
	if err := r.data.do(ctx, "GET", r.data.servicePath(state.ServiceID.ValueString(), "/volumes"), nil, &out); err != nil {
		readFailed(ctx, err, "volume", resp)
		return
	}
	for _, v := range out.Volumes {
		if idStr(v.ID) == state.ID.ValueString() {
			setVolumeModel(&state, v)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *volumeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{}
	if changed(plan.MountPath, state.MountPath) {
		body["mountPath"] = plan.MountPath.ValueString()
	}
	if changed(plan.SizeGB, state.SizeGB) {
		body["sizeGb"] = plan.SizeGB.ValueInt64()
	}
	if changed(plan.BackupEnabled, state.BackupEnabled) && !plan.BackupEnabled.IsNull() {
		body["backupEnabled"] = plan.BackupEnabled.ValueBool()
	}
	vol, err := r.patch(ctx, state.ServiceID.ValueString(), state.ID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update volume", err.Error())
		return
	}
	setVolumeModel(&plan, *vol)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *volumeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.servicePath(state.ServiceID.ValueString(), "/volumes/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "volume", &resp.Diagnostics)
}

// ImportState takes "<service_id>/<volume_id>".
func (r *volumeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	volID := importServiceChild(ctx, req, resp, "<service_id>/<volume_id>")
	if volID == "" {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("id"), volID)...)
}

func setVolumeModel(m *volumeModel, v apiVolume) {
	m.ID = idString(v.ID)
	m.PublicID = types.StringValue(v.PublicID)
	m.ServiceID = idString(v.ServiceID)
	m.Name = types.StringValue(v.Name)
	m.MountPath = types.StringValue(v.MountPath)
	m.SizeGB = types.Int64Value(v.SizeGB)
	m.BackupEnabled = types.BoolValue(v.BackupEnabled)
	m.BlockBacked = types.BoolValue(v.BlockBacked)
	m.Status = types.StringValue(v.Status)
}

// volumeRemovalWait bounds how long a create waits for a volume being removed
// at the same path or name (a replacement: Terraform destroys the old volume,
// then creates the new one, but the agent on the host removes it
// asynchronously).
const volumeRemovalWait = 10 * time.Minute

// createVolumeWhenPathFree retries create while the API answers 409 "… is
// being removed", which clears once the host's agent confirms the old
// volume's removal. Any other error is returned at once.
func createVolumeWhenPathFree(ctx context.Context, create func() error, limit, every time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		err := create()
		var apiErr *client.APIError
		if err == nil || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict ||
			!strings.Contains(apiErr.Message, "is being removed") {
			return err
		}
		if time.Now().Add(every).After(deadline) {
			return fmt.Errorf("%w (waited %s for the old volume's removal)", err, limit)
		}
		tflog.Info(ctx, "waiting for the previous volume to be removed", map[string]any{"error": apiErr.Message})
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(every):
		}
	}
}
