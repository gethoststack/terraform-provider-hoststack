package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewDatabaseResource) }

var (
	_ resource.Resource                   = &databaseResource{}
	_ resource.ResourceWithImportState    = &databaseResource{}
	_ resource.ResourceWithModifyPlan     = &databaseResource{}
	_ resource.ResourceWithValidateConfig = &databaseResource{}
)

// NewDatabaseResource is the hoststack_database resource.
func NewDatabaseResource() resource.Resource { return &databaseResource{} }

type databaseResource struct{ data *ProviderData }

// Mirrors packages/shared: DB_ENGINE, the plan enum (without the legacy
// `free`, which the API silently turns into `starter`) and each plan's
// included storage (DATABASE_SIZES.includedStorageGb).
var (
	databaseEngines         = []string{"postgres", "redis", "mysql", "mariadb", "mongodb"}
	databasePlans           = []string{"micro", "starter", "standard", "pro", "xlarge"}
	databaseIncludedStorage = map[string]int64{"micro": 1, "starter": 5, "standard": 20, "pro": 40, "xlarge": 80}
	// VERSION_UPGRADE_SUPPORTED_ENGINES: the engines the API upgrades in place.
	databaseUpgradableEngines = map[string]bool{"postgres": true, "redis": true}
	cidrPattern               = regexp.MustCompile(`^[0-9A-Fa-f:.]+/[0-9]{1,3}$`)
)

const (
	databaseCreateTimeout  = 30 * time.Minute
	databaseUpgradeTimeout = 60 * time.Minute
)

type databaseModel struct {
	ID                    types.String `tfsdk:"id"`
	PublicID              types.String `tfsdk:"public_id"`
	Name                  types.String `tfsdk:"name"`
	Engine                types.String `tfsdk:"engine"`
	Version               types.String `tfsdk:"version"`
	Plan                  types.String `tfsdk:"plan"`
	Region                types.String `tfsdk:"region"`
	ProjectID             types.String `tfsdk:"project_id"`
	EnvironmentID         types.String `tfsdk:"environment_id"`
	MachineID             types.String `tfsdk:"machine_id"`
	Postgis               types.Bool   `tfsdk:"postgis"`
	Pgvector              types.Bool   `tfsdk:"pgvector"`
	DiskSizeGB            types.Int64  `tfsdk:"disk_size_gb"`
	MemoryMB              types.Int64  `tfsdk:"memory_mb"`
	Status                types.String `tfsdk:"status"`
	Host                  types.String `tfsdk:"host"`
	Port                  types.Int64  `tfsdk:"port"`
	DatabaseName          types.String `tfsdk:"database_name"`
	Username              types.String `tfsdk:"username"`
	Password              types.String `tfsdk:"password"`
	ConnectionURL         types.String `tfsdk:"connection_url"`
	ExternalAccessEnabled types.Bool   `tfsdk:"external_access_enabled"`
	ExternalAllowedIPs    types.Set    `tfsdk:"external_allowed_ips"`
	DeletionProtection    types.Bool   `tfsdk:"deletion_protection"`
	ExternalHost          types.String `tfsdk:"external_host"`
	ExternalPort          types.Int64  `tfsdk:"external_port"`
	ExternalConnectionURL types.String `tfsdk:"external_connection_url"`
}

type apiDatabase struct {
	ID                    int64    `json:"id"`
	PublicID              string   `json:"publicId"`
	ProjectID             int64    `json:"projectId"`
	EnvironmentID         *int64   `json:"environmentId"`
	Name                  string   `json:"name"`
	Engine                string   `json:"engine"`
	Version               string   `json:"version"`
	Plan                  string   `json:"plan"`
	Status                string   `json:"status"`
	Region                string   `json:"region"`
	Host                  *string  `json:"host"`
	Port                  *int64   `json:"port"`
	DatabaseName          *string  `json:"databaseName"`
	Username              *string  `json:"username"`
	DiskSizeGB            int64    `json:"diskSizeGb"`
	MemoryMB              int64    `json:"memoryMb"`
	ServerID              *int64   `json:"serverId"`
	Postgis               bool     `json:"postgis"`
	Pgvector              bool     `json:"pgvector"`
	ExternalAccessEnabled bool     `json:"externalAccessEnabled"`
	ExternalAllowedIPs    []string `json:"externalAllowedIps"`
	DeletionProtection    bool     `json:"deletionProtection"`
}

type apiDatabaseCredentials struct {
	Host                  *string  `json:"host"`
	Port                  *int64   `json:"port"`
	DatabaseName          *string  `json:"databaseName"`
	Username              *string  `json:"username"`
	Password              string   `json:"password"`
	ConnectionURL         string   `json:"connectionUrl"`
	ExternalAccessEnabled bool     `json:"externalAccessEnabled"`
	ExternalHost          *string  `json:"externalHost"`
	ExternalPort          *int64   `json:"externalPort"`
	ExternalConnectionURL *string  `json:"externalConnectionUrl"`
	ExternalAllowedIPs    []string `json:"externalAllowedIps"`
}

func getDatabase(ctx context.Context, d *ProviderData, id string) (*apiDatabase, error) {
	var out struct {
		Database apiDatabase `json:"database"`
	}
	if err := d.do(ctx, "GET", d.teamPath("/api/databases/%s/%s", id), nil, &out); err != nil {
		return nil, err
	}
	return &out.Database, nil
}

// getDatabaseCredentials reads the connection details. It answers nil (no
// error) while the database is still provisioning and has none yet.
func getDatabaseCredentials(ctx context.Context, d *ProviderData, id string) (*apiDatabaseCredentials, error) {
	var out struct {
		Credentials apiDatabaseCredentials `json:"credentials"`
	}
	err := d.do(ctx, "GET", d.teamPath("/api/databases/%s/%s/credentials", id), nil, &out)
	if err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict {
			return nil, nil
		}
		return nil, err
	}
	return &out.Credentials, nil
}

func (r *databaseResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database"
}

func (r *databaseResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A managed database (PostgreSQL, Redis, MySQL, MariaDB or MongoDB) with daily backups.\n\n" +
			"Creating one waits until the database is `available`, so its `connection_url` can be used straight away " +
			"(for example as an environment variable of a service). The credentials are stored in Terraform state: " +
			"protect your state accordingly.\n\n" +
			"**Version upgrades.** Raising `version` on a PostgreSQL or Redis database upgrades it in place, the same " +
			"way the dashboard's *Upgrade* button does: HostStack dumps the data, starts the new version and restores " +
			"into it, keeping the database's id, host, port and credentials. Expect a short outage while that runs; " +
			"Terraform waits for it to finish. Lowering `version`, or changing it on MySQL, MariaDB or MongoDB, is " +
			"refused at plan time — that would need a new database and a data migration, which Terraform will not do " +
			"behind your back.",
		Attributes: map[string]schema.Attribute{
			"id":        idAttribute("Numeric database id."),
			"public_id": publicIDAttribute("Public database id (`db_…`)."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name (1–100 characters). Can be changed in place.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
			"engine": schema.StringAttribute{
				MarkdownDescription: "Database engine: one of " + oneOfList(databaseEngines) + ". Changing it replaces the database (and its data).",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(databaseEngines...)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"version": schema.StringAttribute{
				MarkdownDescription: "Engine version, such as `18` for PostgreSQL or `8` for Redis. Defaults to the engine's " +
					"current default version, which is then recorded here. Raising it on PostgreSQL or Redis upgrades the " +
					"database in place (see above); lowering it is refused.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{stringvalidator.LengthBetween(1, 20)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"plan": schema.StringAttribute{
				MarkdownDescription: "Size: one of " + oneOfList(databasePlans) + ". Defaults to `starter`. Changed in place; " +
					"the database restarts with the new memory limit.",
				Optional:   true,
				Computed:   true,
				Default:    stringdefault.StaticString("starter"),
				Validators: []validator.String{stringvalidator.OneOf(databasePlans...)},
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "Region. Defaults to `eu-central-1`, currently the only region open for new databases. Changing it replaces the database.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("eu-central-1"),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"project_id": parentIDAttribute("Project the database belongs to. Changing it replaces the database."),
			"environment_id": schema.StringAttribute{
				MarkdownDescription: "Environment inside the project. Defaults to the project's default (Production) environment. Changing it replaces the database.",
				Optional:            true,
				Computed:            true,
				Validators:          numericIDValidators(),
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIfConfigured(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"machine_id": schema.StringAttribute{
				MarkdownDescription: "Run the database on one of the team's own machines (the `id` of a `hoststack_machine` data source) " +
					"instead of HostStack's servers. Such a database is reachable only from services on the same machine. " +
					"Changing it replaces the database: its data lives on that machine's disk. Set `deletion_protection` " +
					"to make such a replace fail instead of deleting the data.",
				Optional:      true,
				Validators:    numericIDValidators(),
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"postgis": schema.BoolAttribute{
				MarkdownDescription: "PostgreSQL only: use the PostGIS image so `CREATE EXTENSION postgis` works. Cannot be combined with `pgvector`. Defaults to `false`. Changing it replaces the database.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"pgvector": schema.BoolAttribute{
				MarkdownDescription: "PostgreSQL only: use the pgvector image so `CREATE EXTENSION vector` works. Cannot be combined with `postgis`. Defaults to `false`. Changing it replaces the database.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"disk_size_gb": schema.Int64Attribute{
				MarkdownDescription: "Disk size in GB (1–1024). Defaults to the storage included in `plan` (micro 1, starter 5, " +
					"standard 20, pro 40, xlarge 80) and can never be below it. Disks only grow: raising it resizes the volume " +
					"online, lowering it is refused.",
				Optional:   true,
				Computed:   true,
				Validators: []validator.Int64{int64validator.Between(1, 1024)},
			},
			"memory_mb": schema.Int64Attribute{
				MarkdownDescription: "Memory limit in MB that comes with `plan`.",
				Computed:            true,
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Lifecycle status: `creating`, `available`, `migrating` (during an upgrade), `suspended`, `deleting` or `error`.",
				Computed:            true,
			},
			"host": schema.StringAttribute{
				MarkdownDescription: "Host name services in the same project connect to.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"port": schema.Int64Attribute{
				MarkdownDescription: "Port services in the same project connect to.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"database_name": schema.StringAttribute{
				MarkdownDescription: "Name of the database inside the engine (null for Redis).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"username": schema.StringAttribute{
				MarkdownDescription: "User to connect as (null for engines without users).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"password": schema.StringAttribute{
				MarkdownDescription: "Password. Requires an API key with full access.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"connection_url": schema.StringAttribute{
				MarkdownDescription: "Complete connection URL (`postgresql://user:password@host:port/db`, `redis://…`) for services in the same project.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"deletion_protection": schema.BoolAttribute{
				MarkdownDescription: "While `true`, HostStack refuses to delete the database: a `destroy`, or a plan that replaces it " +
					"(a `machine_id`, `engine` or `region` change), fails at the delete and nothing is removed. Set it to `false` " +
					"and apply first to delete on purpose. Left out of the config, the current setting is kept, so protection turned " +
					"on in the dashboard stays on; removing the line does not turn it off. A new database starts with `true` in a " +
					"Production environment and `false` elsewhere, so set `false` on one you mean to destroy again. Restoring " +
					"another database's backup over a protected one is refused too. " +
					"Changed in place.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"external_access_enabled": schema.BoolAttribute{
				MarkdownDescription: "Publish the database on a public host and port with TLS required, for connections from " +
					"outside HostStack. PostgreSQL only, and not for databases on your own machines. Defaults to `false`. " +
					"Changed in place.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"external_allowed_ips": schema.SetAttribute{
				MarkdownDescription: "Source addresses allowed to use the public endpoint, as CIDRs (`203.0.113.0/24`, `2001:db8::/32`), " +
					"at most 50. Unset means any address (the password is still required). Applies only while " +
					"`external_access_enabled` is `true`.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtMost(50),
					setvalidator.ValueStringsAre(
						stringvalidator.LengthBetween(1, 64),
						stringvalidator.RegexMatches(cidrPattern, "must be an IPv4 or IPv6 CIDR such as 203.0.113.0/24"),
					),
				},
			},
			"external_host": schema.StringAttribute{
				MarkdownDescription: "Public host name, while external access is enabled.",
				Computed:            true,
			},
			"external_port": schema.Int64Attribute{
				MarkdownDescription: "Public port, while external access is enabled.",
				Computed:            true,
			},
			"external_connection_url": schema.StringAttribute{
				MarkdownDescription: "Connection URL for the public endpoint, while external access is enabled.",
				Computed:            true,
				Sensitive:           true,
			},
		},
	}
}

func (r *databaseResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

func (r *databaseResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg databaseModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	engineKnown := known(cfg.Engine)
	if cfg.Postgis.ValueBool() && engineKnown && cfg.Engine.ValueString() != "postgres" {
		resp.Diagnostics.AddAttributeError(path.Root("postgis"), "PostGIS needs PostgreSQL", "postgis is only available for engine = \"postgres\".")
	}
	if cfg.Pgvector.ValueBool() && engineKnown && cfg.Engine.ValueString() != "postgres" {
		resp.Diagnostics.AddAttributeError(path.Root("pgvector"), "pgvector needs PostgreSQL", "pgvector is only available for engine = \"postgres\".")
	}
	if cfg.Postgis.ValueBool() && cfg.Pgvector.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("pgvector"), "Choose PostGIS or pgvector",
			"postgis and pgvector use different base images and cannot both be enabled on one database.")
	}
	if cfg.ExternalAccessEnabled.ValueBool() && engineKnown && cfg.Engine.ValueString() != "postgres" {
		resp.Diagnostics.AddAttributeError(path.Root("external_access_enabled"), "External access needs PostgreSQL",
			"External access is only available for PostgreSQL databases today.")
	}
}

// ModifyPlan catches, before anything is applied, the changes the API would
// refuse half-way through an apply: shrinking a disk, a disk smaller than the
// plan includes, and version changes that are not in-place upgrades.
func (r *databaseResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	var plan, cfg databaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var state *databaseModel
	if !req.State.Raw.IsNull() {
		state = &databaseModel{}
		resp.Diagnostics.Append(req.State.Get(ctx, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	replacing := state != nil && known(plan.Engine) && plan.Engine.ValueString() != state.Engine.ValueString()

	if known(cfg.DiskSizeGB) && known(plan.Plan) {
		if inc, ok := databaseIncludedStorage[plan.Plan.ValueString()]; ok && cfg.DiskSizeGB.ValueInt64() < inc {
			resp.Diagnostics.AddAttributeError(path.Root("disk_size_gb"), "Disk smaller than the plan includes",
				fmt.Sprintf("plan %q includes %d GB of disk; disk_size_gb must be at least %d.", plan.Plan.ValueString(), inc, inc))
		}
	}

	if state == nil || replacing {
		return
	}

	// Disk: only grows. Unset in config, it follows the plan — the API raises
	// it to the new plan's included storage and never lowers it.
	if known(cfg.DiskSizeGB) {
		if cfg.DiskSizeGB.ValueInt64() < state.DiskSizeGB.ValueInt64() {
			resp.Diagnostics.AddAttributeError(path.Root("disk_size_gb"), "Disks cannot shrink",
				fmt.Sprintf("disk_size_gb is %d GB now and cannot be lowered to %d. Create a new database and migrate the data to shrink it.",
					state.DiskSizeGB.ValueInt64(), cfg.DiskSizeGB.ValueInt64()))
		}
	} else if plan.Plan.ValueString() == state.Plan.ValueString() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("disk_size_gb"), state.DiskSizeGB)...)
	} else if inc, ok := databaseIncludedStorage[plan.Plan.ValueString()]; ok && inc <= state.DiskSizeGB.ValueInt64() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("disk_size_gb"), state.DiskSizeGB)...)
	}
	if plan.Plan.ValueString() == state.Plan.ValueString() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("memory_mb"), state.MemoryMB)...)
	}
	if plan.ExternalAccessEnabled.Equal(state.ExternalAccessEnabled) && plan.ExternalAllowedIPs.Equal(state.ExternalAllowedIPs) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("external_host"), state.ExternalHost)...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("external_port"), state.ExternalPort)...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("external_connection_url"), state.ExternalConnectionURL)...)
	}

	// Version: in place only as an upgrade on an engine that supports one.
	if known(cfg.Version) && cfg.Version.ValueString() != state.Version.ValueString() {
		from, to, engine := state.Version.ValueString(), cfg.Version.ValueString(), state.Engine.ValueString()
		switch {
		case !databaseUpgradableEngines[engine]:
			resp.Diagnostics.AddAttributeError(path.Root("version"), "Version cannot be changed in place",
				fmt.Sprintf("HostStack cannot upgrade %s databases in place yet (only PostgreSQL and Redis). Keep version = %q, "+
					"or create a new database at %s and migrate the data.", engine, from, to))
		case compareVersions(to, from) <= 0:
			resp.Diagnostics.AddAttributeError(path.Root("version"), "Databases cannot be downgraded",
				fmt.Sprintf("version can only be raised (it is %s now, the configuration says %s). To run an older version, "+
					"create a new database and migrate the data.", from, to))
		default:
			resp.Diagnostics.AddAttributeWarning(path.Root("version"), "In-place version upgrade",
				fmt.Sprintf("%s will be upgraded from %s to %s in place: the data is dumped and restored into the new version, "+
					"with a short outage while that runs.", engine, from, to))
		}
	}
}

// compareVersions compares dotted numeric versions like the API does
// ("8" == "8.0"); non-numeric parts compare equal.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var da, db int
		var errA, errB error
		if i < len(pa) {
			da, errA = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			db, errB = strconv.Atoi(pb[i])
		}
		if errA != nil || errB != nil {
			return 0
		}
		if da != db {
			return da - db
		}
	}
	return 0
}

func (r *databaseResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan databaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID := parseID(plan.ProjectID, "project_id", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"name":      plan.Name.ValueString(),
		"engine":    plan.Engine.ValueString(),
		"plan":      plan.Plan.ValueString(),
		"region":    plan.Region.ValueString(),
		"projectId": projectID,
	}
	if known(plan.Version) {
		body["version"] = plan.Version.ValueString()
	}
	if known(plan.EnvironmentID) {
		body["environmentId"] = parseID(plan.EnvironmentID, "environment_id", &resp.Diagnostics)
	}
	if known(plan.MachineID) {
		body["machineId"] = parseID(plan.MachineID, "machine_id", &resp.Diagnostics)
	}
	if plan.Postgis.ValueBool() {
		body["postgis"] = true
	}
	if plan.Pgvector.ValueBool() {
		body["pgvector"] = true
	}
	// Only what the config says: left out, the API picks the environment's default.
	if known(plan.DeletionProtection) {
		body["deletionProtection"] = plan.DeletionProtection.ValueBool()
	}
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		Database apiDatabase `json:"database"`
	}
	if err := r.data.do(ctx, "POST", r.data.teamPath("/api/databases/%s"), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to create database", err.Error())
		return
	}
	id := strconv.FormatInt(out.Database.ID, 10)
	plan.ID = types.StringValue(id)

	// From here on the database exists: whatever fails, record it in state so
	// Terraform marks it tainted instead of losing track of it.
	fail := func(summary string, err error) {
		resp.Diagnostics.AddError(summary, err.Error())
		r.read(ctx, &plan, &diag.Diagnostics{})
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
	if err := waitDatabaseStatus(ctx, r.data, id, databaseCreateTimeout, ""); err != nil {
		fail("Database did not become available", err)
		return
	}
	db, err := getDatabase(ctx, r.data, id)
	if err != nil {
		fail("Failed to read database", err)
		return
	}
	if known(plan.DiskSizeGB) && plan.DiskSizeGB.ValueInt64() > db.DiskSizeGB {
		if err := r.data.do(ctx, "PATCH", r.data.teamPath("/api/databases/%s/%s", id), map[string]any{"diskSizeGb": plan.DiskSizeGB.ValueInt64()}, nil); err != nil {
			fail("Failed to resize database disk", err)
			return
		}
	}
	if plan.ExternalAccessEnabled.ValueBool() {
		if err := r.setExternalAccess(ctx, &plan); err != nil {
			fail("Failed to enable external access", err)
			return
		}
	}
	r.read(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *databaseResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state databaseModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.load(ctx, &state); err != nil {
		readFailed(ctx, err, "database", resp)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *databaseResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state databaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	plan.ID = state.ID

	patch := map[string]any{}
	if plan.Name.ValueString() != state.Name.ValueString() {
		patch["name"] = plan.Name.ValueString()
	}
	if plan.Plan.ValueString() != state.Plan.ValueString() {
		patch["plan"] = plan.Plan.ValueString()
	}
	if known(plan.DiskSizeGB) && plan.DiskSizeGB.ValueInt64() != state.DiskSizeGB.ValueInt64() {
		patch["diskSizeGb"] = plan.DiskSizeGB.ValueInt64()
	}
	if known(plan.DeletionProtection) && !plan.DeletionProtection.Equal(state.DeletionProtection) {
		patch["deletionProtection"] = plan.DeletionProtection.ValueBool()
	}
	if len(patch) > 0 {
		if err := r.data.do(ctx, "PATCH", r.data.teamPath("/api/databases/%s/%s", id), patch, nil); err != nil {
			resp.Diagnostics.AddError("Failed to update database", err.Error())
			return
		}
	}

	if !plan.ExternalAccessEnabled.Equal(state.ExternalAccessEnabled) || !plan.ExternalAllowedIPs.Equal(state.ExternalAllowedIPs) {
		if err := r.setExternalAccess(ctx, &plan); err != nil {
			resp.Diagnostics.AddError("Failed to change external access", err.Error())
			r.read(ctx, &plan, &diag.Diagnostics{})
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			return
		}
	}

	if known(plan.Version) && plan.Version.ValueString() != state.Version.ValueString() {
		target := plan.Version.ValueString()
		err := r.data.do(ctx, "POST", r.data.teamPath("/api/databases/%s/%s/upgrade-version", id), map[string]any{"version": target}, nil)
		if err == nil {
			err = waitDatabaseStatus(ctx, r.data, id, databaseUpgradeTimeout, target)
		}
		if err != nil {
			resp.Diagnostics.AddError("Failed to upgrade database version", err.Error())
			r.read(ctx, &plan, &diag.Diagnostics{})
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			return
		}
	}

	r.read(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *databaseResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state databaseModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.teamPath("/api/databases/%s/%s", state.ID.ValueString()), nil, nil)
	deleteFailed(err, "database", &resp.Diagnostics)
}

// ImportState takes the numeric id or the public id (`db_…`).
func (r *databaseResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importNumericID(ctx, req, resp, func(publicID string) (int64, error) {
		return lookupPublicID(ctx, r.data, r.data.teamPath("/api/databases/%s"), publicID,
			func(o *struct {
				Databases []idPair `json:"databases"`
			}) []idPair {
				return o.Databases
			})
	})
}

func (r *databaseResource) setExternalAccess(ctx context.Context, m *databaseModel) error {
	body := map[string]any{"enabled": m.ExternalAccessEnabled.ValueBool()}
	if m.ExternalAccessEnabled.ValueBool() {
		var ips []string
		if known(m.ExternalAllowedIPs) {
			var d diag.Diagnostics
			ips = listStrings(ctx, m.ExternalAllowedIPs, &d)
			if d.HasError() {
				return fmt.Errorf("reading external_allowed_ips")
			}
		}
		if ips == nil {
			ips = []string{}
		}
		body["allowedIps"] = ips
	}
	return r.data.do(ctx, "POST", r.data.teamPath("/api/databases/%s/%s/external-access", m.ID.ValueString()), body, nil)
}

// read is load for Create/Update, reporting a failure as a diagnostic.
func (r *databaseResource) read(ctx context.Context, m *databaseModel, diags *diag.Diagnostics) {
	if err := r.load(ctx, m); err != nil {
		diags.AddError("Failed to read database", err.Error())
	}
}

func (r *databaseResource) load(ctx context.Context, m *databaseModel) error {
	db, err := getDatabase(ctx, r.data, m.ID.ValueString())
	if err != nil {
		return err
	}
	creds, err := getDatabaseCredentials(ctx, r.data, m.ID.ValueString())
	if err != nil {
		return fmt.Errorf("reading credentials: %w", err)
	}
	setDatabaseModel(m, db, creds)
	m.MachineID, err = machineIDForServer(ctx, r.data, db.ServerID)
	return err
}

// machineIDForServer reports the server a database or service runs on as a
// machine id when it is one of the team's own machines, and null when it is
// HostStack's: the API's serverId covers both.
func machineIDForServer(ctx context.Context, d *ProviderData, serverID *int64) (types.String, error) {
	if serverID == nil {
		return types.StringNull(), nil
	}
	machines, err := listMachines(ctx, d)
	if err != nil {
		return types.StringNull(), fmt.Errorf("listing machines: %w", err)
	}
	for _, mc := range machines {
		if mc.ID == *serverID {
			return idString(mc.ID), nil
		}
	}
	return types.StringNull(), nil
}

func setDatabaseModel(m *databaseModel, db *apiDatabase, creds *apiDatabaseCredentials) {
	m.ID = idString(db.ID)
	m.PublicID = types.StringValue(db.PublicID)
	m.Name = types.StringValue(db.Name)
	m.Engine = types.StringValue(db.Engine)
	m.Version = types.StringValue(db.Version)
	m.Plan = types.StringValue(db.Plan)
	m.Region = types.StringValue(db.Region)
	m.ProjectID = idString(db.ProjectID)
	m.EnvironmentID = optIDString(db.EnvironmentID)
	m.Postgis = types.BoolValue(db.Postgis)
	m.Pgvector = types.BoolValue(db.Pgvector)
	m.DiskSizeGB = types.Int64Value(db.DiskSizeGB)
	m.MemoryMB = types.Int64Value(db.MemoryMB)
	m.Status = types.StringValue(db.Status)
	m.Host = optString(db.Host)
	m.Port = optInt64(db.Port)
	m.DatabaseName = optStringEmptyNull(db.DatabaseName)
	m.Username = optStringEmptyNull(db.Username)
	m.ExternalAccessEnabled = types.BoolValue(db.ExternalAccessEnabled)
	m.DeletionProtection = types.BoolValue(db.DeletionProtection)
	// The API keeps the last allowlist after external access is turned off;
	// it means nothing then, so state keeps what the configuration says. An
	// empty allowlist is "any address", written as null unless the
	// configuration spelled it as [].
	switch {
	case db.ExternalAccessEnabled && len(db.ExternalAllowedIPs) > 0:
		m.ExternalAllowedIPs = stringSet(db.ExternalAllowedIPs)
	case db.ExternalAccessEnabled && !(known(m.ExternalAllowedIPs) && len(m.ExternalAllowedIPs.Elements()) == 0):
		m.ExternalAllowedIPs = types.SetNull(types.StringType)
	case m.ExternalAllowedIPs.IsUnknown():
		m.ExternalAllowedIPs = types.SetNull(types.StringType)
	}
	m.ExternalHost, m.ExternalPort, m.ExternalConnectionURL = types.StringNull(), types.Int64Null(), types.StringNull()
	if creds == nil {
		// Still provisioning: keep what we had, never unknown.
		if m.Password.IsUnknown() {
			m.Password = types.StringNull()
		}
		if m.ConnectionURL.IsUnknown() {
			m.ConnectionURL = types.StringNull()
		}
		return
	}
	m.Password = types.StringValue(creds.Password)
	m.ConnectionURL = types.StringValue(creds.ConnectionURL)
	if creds.ExternalAccessEnabled {
		m.ExternalHost = optString(creds.ExternalHost)
		m.ExternalPort = optInt64(creds.ExternalPort)
		m.ExternalConnectionURL = optString(creds.ExternalConnectionURL)
	}
}

// waitDatabaseStatus waits until the database is `available` (and, for an
// upgrade, on the target version). Status `error`, or an upgrade that is
// `available` again on the old version — how a failed upgrade ends, since the
// API flips the row to `migrating` before it answers — fails the wait.
func waitDatabaseStatus(ctx context.Context, d *ProviderData, id string, timeout time.Duration, targetVersion string) error {
	return waitUntil(ctx, timeout, "the database to become available", func(ctx context.Context) (bool, error) {
		db, err := getDatabase(ctx, d, id)
		if err != nil {
			return false, err
		}
		switch db.Status {
		case "available":
			if targetVersion == "" || compareVersions(db.Version, targetVersion) == 0 {
				return true, nil
			}
			return false, fmt.Errorf("the upgrade to %s did not complete: the database is available again on version %s. "+
				"See the database's activity log in the dashboard for the reason", targetVersion, db.Version)
		case "error":
			return false, fmt.Errorf("the database is in status \"error\"; see the dashboard for the reason")
		default: // creating, migrating
			return false, nil
		}
	})
}
