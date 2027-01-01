package provider

import (
	"context"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerDataSource(NewDatabaseDataSource) }

var _ datasource.DataSourceWithConfigValidators = &databaseDataSource{}

// NewDatabaseDataSource is the hoststack_database data source.
func NewDatabaseDataSource() datasource.DataSource { return &databaseDataSource{} }

type databaseDataSource struct{ data *ProviderData }

func (d *databaseDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database"
}

func (d *databaseDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	secret := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true, Sensitive: true}
	}
	num := func(desc string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: desc, Computed: true}
	}
	flag := func(desc string) schema.BoolAttribute {
		return schema.BoolAttribute{MarkdownDescription: desc, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Look up an existing managed database by `id` or `name` — typically to hand its `connection_url` " +
			"to a service when the database itself is managed elsewhere. Reading the credentials needs an API key with full access.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Numeric database id. Set exactly one of `id` and `name`.",
				Optional:            true,
				Computed:            true,
				Validators:          numericIDValidators(),
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Database name (exact match). Fails when more than one database has it; narrow it with `project_id`.",
				Optional:            true,
				Computed:            true,
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "With `name`: only look in this project.",
				Optional:            true,
				Computed:            true,
				Validators:          numericIDValidators(),
			},
			"public_id":               str("Public database id (`db_…`)."),
			"engine":                  str("`postgres`, `redis`, `mysql`, `mariadb` or `mongodb`."),
			"version":                 str("Engine version."),
			"plan":                    str("Size: `micro`, `starter`, `standard`, `pro` or `xlarge`."),
			"region":                  str("Region."),
			"environment_id":          str("Environment the database is in."),
			"machine_id":              str("The team's own machine the database runs on, or null when it runs on HostStack's servers."),
			"postgis":                 flag("Whether it runs the PostGIS image."),
			"pgvector":                flag("Whether it runs the pgvector image."),
			"disk_size_gb":            num("Disk size in GB."),
			"memory_mb":               num("Memory limit in MB."),
			"status":                  str("`creating`, `available`, `migrating`, `suspended`, `deleting` or `error`."),
			"host":                    str("Host name services in the same project connect to."),
			"port":                    num("Port services in the same project connect to."),
			"database_name":           str("Name of the database inside the engine."),
			"username":                str("User to connect as."),
			"password":                secret("Password."),
			"connection_url":          secret("Complete connection URL for services in the same project."),
			"external_access_enabled": flag("Whether the database is published on a public endpoint."),
			"external_allowed_ips": schema.SetAttribute{
				MarkdownDescription: "Source CIDRs allowed on the public endpoint; null means any.",
				Computed:            true,
				ElementType:         types.StringType,
			},
			"deletion_protection":     flag("Whether deleting the database is refused until protection is turned off."),
			"external_host":           str("Public host name, while external access is enabled."),
			"external_port":           num("Public port, while external access is enabled."),
			"external_connection_url": secret("Connection URL for the public endpoint, while external access is enabled."),
		},
	}
}

func (d *databaseDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")),
		datasourcevalidator.Conflicting(path.MatchRoot("id"), path.MatchRoot("project_id")),
	}
}

func (d *databaseDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureDataSource(req, resp)
}

func (d *databaseDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m databaseModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !known(m.ID) {
		p := d.data.teamPath("/api/databases/%s")
		if known(m.ProjectID) {
			p += "?projectId=" + m.ProjectID.ValueString()
		}
		var out struct {
			Databases []apiDatabase `json:"databases"`
		}
		if err := d.data.do(ctx, "GET", p, nil, &out); err != nil {
			resp.Diagnostics.AddError("Failed to list databases", err.Error())
			return
		}
		var ids []int64
		for _, db := range out.Databases {
			if db.Name == m.Name.ValueString() {
				ids = append(ids, db.ID)
			}
		}
		id, err := exactlyOne(ids, "database", m.Name.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Database not found", err.Error())
			return
		}
		m.ID = types.StringValue(strconv.FormatInt(id, 10))
	}
	// A data source has no configuration for the external allowlist to
	// honour, so it reports the API's list as is.
	m.ExternalAllowedIPs = types.SetUnknown(types.StringType)
	r := &databaseResource{data: d.data}
	if err := r.load(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Failed to read database", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
