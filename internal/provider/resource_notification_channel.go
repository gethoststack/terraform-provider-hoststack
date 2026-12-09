package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewNotificationChannelResource) }

var (
	_ resource.Resource                   = &notificationChannelResource{}
	_ resource.ResourceWithImportState    = &notificationChannelResource{}
	_ resource.ResourceWithValidateConfig = &notificationChannelResource{}
)

// NewNotificationChannelResource is the hoststack_notification_channel resource.
func NewNotificationChannelResource() resource.Resource { return &notificationChannelResource{} }

type notificationChannelResource struct{ data *ProviderData }

var (
	notificationChannelTypes = []string{"slack", "discord", "email"}
	emailPattern             = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	webhookURLPattern        = regexp.MustCompile(`(?i)^https?://\S+$`)
)

type notificationChannelModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Type           types.String `tfsdk:"type"`
	WebhookURL     types.String `tfsdk:"webhook_url"`
	Events         types.Set    `tfsdk:"events"`
	Active         types.Bool   `tfsdk:"active"`
	AutoDisabledAt types.String `tfsdk:"auto_disabled_at"`
}

type apiNotificationChannel struct {
	ID             int64    `json:"id"`
	Type           string   `json:"type"`
	Name           string   `json:"name"`
	Active         bool     `json:"active"`
	Events         []string `json:"events"`
	AutoDisabledAt *string  `json:"autoDisabledAt"`
}

func (r *notificationChannelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_notification_channel"
}

func (r *notificationChannelResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Where the team's alerts go: a Slack or Discord webhook, or an email address, and which events it receives. " +
			"A team can have up to 20 channels.\n\n" +
			"HostStack stores the webhook URL encrypted and never returns it, so Terraform keeps the configured value " +
			"and cannot detect a change made in the dashboard. After `terraform import`, the first apply records the " +
			"configured `webhook_url` without replacing the channel.\n\n" +
			"A channel whose deliveries keep failing is switched off automatically (`active` becomes `false` and " +
			"`auto_disabled_at` is set); the next apply switches it back on if the configuration says `active = true`.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("Numeric channel id."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name (1–128 characters). Changed in place.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 128)},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "One of " + oneOfList(notificationChannelTypes) + ". Changing it replaces the channel.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(notificationChannelTypes...)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"webhook_url": schema.StringAttribute{
				MarkdownDescription: "For `slack` and `discord`, the incoming-webhook URL (it must resolve to a public address); " +
					"for `email`, the address to send to. Up to 500 characters. Write-only: the API never returns it. " +
					"Changing it replaces the channel.",
				Required:   true,
				Sensitive:  true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 500)},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
						// An imported channel has no recorded URL: adopt the configured one.
						resp.RequiresReplace = !req.StateValue.IsNull()
					}, "Replaces the channel when the URL changes (not after an import, when no URL was recorded).",
						"Replaces the channel when the URL changes (not after an import, when no URL was recorded)."),
				},
			},
			"events": schema.SetAttribute{
				MarkdownDescription: "Events to send to this channel. A channel with no events receives nothing. Defaults to none. " +
					"Changed in place. Event names when this provider version was released: " + oneOfList(notificationChannelEvents) +
					". The API validates the list, so an event added to HostStack later works without a provider upgrade.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Default:     setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
				Validators: []validator.Set{
					setvalidator.ValueStringsAre(stringvalidator.RegexMatches(eventNamePattern, "must be an event name such as deploy.failed")),
				},
			},
			"active": schema.BoolAttribute{
				MarkdownDescription: "Whether the channel sends anything. Defaults to `true`. Changed in place.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"auto_disabled_at": schema.StringAttribute{
				MarkdownDescription: "When HostStack switched the channel off after repeated delivery failures (RFC 3339), or null.",
				Computed:            true,
			},
		},
	}
}

func (r *notificationChannelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *notificationChannelResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg notificationChannelModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || !known(cfg.Type) || !known(cfg.WebhookURL) {
		return
	}
	if cfg.Type.ValueString() == "email" {
		if !emailPattern.MatchString(cfg.WebhookURL.ValueString()) {
			resp.Diagnostics.AddAttributeError(path.Root("webhook_url"), "Invalid email address", "For type = \"email\", webhook_url must be an email address.")
		}
	} else if !webhookURLPattern.MatchString(cfg.WebhookURL.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("webhook_url"), "Invalid webhook URL",
			fmt.Sprintf("For type = %q, webhook_url must be the http(s) URL of the incoming webhook.", cfg.Type.ValueString()))
	}
}

func (r *notificationChannelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan notificationChannelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	events := listStrings(ctx, plan.Events, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if events == nil {
		events = []string{}
	}
	body := map[string]any{
		"type":       plan.Type.ValueString(),
		"name":       plan.Name.ValueString(),
		"webhookUrl": plan.WebhookURL.ValueString(),
		"events":     events,
	}
	var out struct {
		Channel apiNotificationChannel `json:"channel"`
	}
	if err := r.data.do(ctx, "POST", r.data.teamPath("/api/notifications/%s/channels"), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to create notification channel", err.Error())
		return
	}
	plan.ID = idString(out.Channel.ID)
	// Create has no `active`; a channel that should start switched off is a PATCH.
	if !plan.Active.ValueBool() {
		if err := r.patch(ctx, plan.ID.ValueString(), map[string]any{"active": false}); err != nil {
			resp.Diagnostics.AddError("Failed to switch notification channel off", err.Error())
		}
	}
	r.read(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *notificationChannelResource) patch(ctx context.Context, id string, body map[string]any) error {
	return r.data.do(ctx, "PATCH", r.data.teamPath("/api/notifications/%s/channels/%s", id), body, nil)
}

func (r *notificationChannelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state notificationChannelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.load(ctx, &state); err != nil {
		readFailed(ctx, err, "notification channel", resp)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *notificationChannelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state notificationChannelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	events := listStrings(ctx, plan.Events, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if events == nil {
		events = []string{}
	}
	body := map[string]any{"name": plan.Name.ValueString(), "active": plan.Active.ValueBool(), "events": events}
	if err := r.patch(ctx, plan.ID.ValueString(), body); err != nil {
		resp.Diagnostics.AddError("Failed to update notification channel", err.Error())
		return
	}
	r.read(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *notificationChannelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state notificationChannelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.teamPath("/api/notifications/%s/channels/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "notification channel", &resp.Diagnostics)
}

// ImportState takes the numeric channel id. The webhook URL cannot be read
// back; the first apply after the import records the configured one.
func (r *notificationChannelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importNumericID(ctx, req, resp, nil)
}

func (r *notificationChannelResource) read(ctx context.Context, m *notificationChannelModel, diags *diag.Diagnostics) {
	if err := r.load(ctx, m); err != nil {
		diags.AddError("Failed to read notification channel", err.Error())
	}
}

// load finds the channel in the team's list (there is no GET for one channel).
func (r *notificationChannelResource) load(ctx context.Context, m *notificationChannelModel) error {
	var out struct {
		Channels []apiNotificationChannel `json:"channels"`
	}
	if err := r.data.do(ctx, "GET", r.data.teamPath("/api/notifications/%s/channels"), nil, &out); err != nil {
		return err
	}
	for _, ch := range out.Channels {
		if strconv.FormatInt(ch.ID, 10) == m.ID.ValueString() {
			m.Name = types.StringValue(ch.Name)
			m.Type = types.StringValue(ch.Type)
			m.Active = types.BoolValue(ch.Active)
			events := ch.Events
			if events == nil {
				events = []string{}
			}
			m.Events = stringSet(events)
			m.AutoDisabledAt = optString(ch.AutoDisabledAt)
			// webhook_url: never returned in clear text; keep what we have.
			if m.WebhookURL.IsUnknown() {
				m.WebhookURL = types.StringNull()
			}
			return nil
		}
	}
	return notFound("notification channel " + m.ID.ValueString())
}

var eventNamePattern = regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)+$`)
