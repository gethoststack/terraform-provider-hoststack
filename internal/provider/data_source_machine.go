package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerDataSource(NewMachineDataSource) }

var _ datasource.DataSourceWithConfigValidators = &machineDataSource{}

// NewMachineDataSource is the hoststack_machine data source.
func NewMachineDataSource() datasource.DataSource { return &machineDataSource{} }

type machineDataSource struct{ data *ProviderData }

// apiMachine is one row of GET /api/machines/:team (toMachineDto in
// apps/api/src/controllers/machine.controller.ts).
type apiMachine struct {
	ID                   int64   `json:"id"`
	Hostname             string  `json:"hostname"`
	Name                 string  `json:"name"`
	Status               string  `json:"status"`
	Kind                 string  `json:"kind"`
	Enrolled             bool    `json:"enrolled"`
	TotalMemoryMB        *int64  `json:"totalMemoryMb"`
	TotalCPUCores        *int64  `json:"totalCpuCores"`
	MemorySharePercent   *int64  `json:"memorySharePercent"`
	MemoryShareMB        *int64  `json:"memoryShareMb"`
	WholeMachineMemoryMB *int64  `json:"wholeMachineMemoryMb"`
	CPUBurst             *bool   `json:"cpuBurst"`
	OffsiteBackups       bool    `json:"offsiteBackups"`
	LastHeartbeatAt      *string `json:"lastHeartbeatAt"`
	AgentBuild           string  `json:"agentBuild"`
	GPU                  *struct {
		Name   string `json:"name"`
		Vendor string `json:"vendor"`
	} `json:"gpu"`
	Workloads struct {
		DevBoxes  int64 `json:"devBoxes"`
		Services  int64 `json:"services"`
		Databases int64 `json:"databases"`
	} `json:"workloads"`
}

func listMachines(ctx context.Context, d *ProviderData) ([]apiMachine, error) {
	var out struct {
		Machines []apiMachine `json:"machines"`
	}
	if err := d.do(ctx, "GET", d.teamPath("/api/machines/%s"), nil, &out); err != nil {
		return nil, err
	}
	return out.Machines, nil
}

type machineModel struct {
	ID                   types.String `tfsdk:"id"`
	Name                 types.String `tfsdk:"name"`
	Hostname             types.String `tfsdk:"hostname"`
	Status               types.String `tfsdk:"status"`
	Kind                 types.String `tfsdk:"kind"`
	Enrolled             types.Bool   `tfsdk:"enrolled"`
	TotalMemoryMB        types.Int64  `tfsdk:"total_memory_mb"`
	TotalCPUCores        types.Int64  `tfsdk:"total_cpu_cores"`
	MemorySharePercent   types.Int64  `tfsdk:"memory_share_percent"`
	MemoryShareMB        types.Int64  `tfsdk:"memory_share_mb"`
	WholeMachineMemoryMB types.Int64  `tfsdk:"whole_machine_memory_mb"`
	CPUBurst             types.Bool   `tfsdk:"cpu_burst"`
	OffsiteBackups       types.Bool   `tfsdk:"offsite_backups"`
	GPUName              types.String `tfsdk:"gpu_name"`
	LastHeartbeatAt      types.String `tfsdk:"last_heartbeat_at"`
	AgentBuild           types.String `tfsdk:"agent_build"`
	ServiceCount         types.Int64  `tfsdk:"service_count"`
	DatabaseCount        types.Int64  `tfsdk:"database_count"`
	DevBoxCount          types.Int64  `tfsdk:"dev_box_count"`
}

func (d *machineDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_machine"
}

func (d *machineDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedInt := func(desc string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: desc, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Look up one of the team's own machines (a server or desktop enrolled with the HostStack agent) " +
			"by `id` or `name`, to place a database or service on it with `machine_id`.\n\n" +
			"Machines are enrolled from the dashboard or the CLI (`hoststack machine add`), not with Terraform: enrolling " +
			"means running an installer on the machine itself.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Numeric machine id — what `machine_id` takes. Set exactly one of `id` and `name`.",
				Optional:            true,
				Computed:            true,
				Validators:          numericIDValidators(),
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name the owner gave the machine, such as `desktop` (case-insensitive). The internal `hostname` matches too.",
				Optional:            true,
				Computed:            true,
			},
			"hostname":                dsComputedString("HostStack's internal name for the machine, such as `byo-t3-desktop`."),
			"status":                  dsComputedString("`provisioning` until the installer has run, then `active` or `offline` as its agent connects and disconnects."),
			"kind":                    dsComputedString("`byo` (your own hardware) or `infra` (first-party infrastructure reserved for one project)."),
			"enrolled":                schema.BoolAttribute{MarkdownDescription: "Whether the installer has run and the machine is paired.", Computed: true},
			"total_memory_mb":         computedInt("Memory the machine reports, in MB. Null until it has reported."),
			"total_cpu_cores":         computedInt("CPU cores the machine reports. Null until it has reported."),
			"memory_share_percent":    computedInt("Share of the machine's memory HostStack may use, 10–100 %."),
			"memory_share_mb":         computedInt("That share in MB."),
			"whole_machine_memory_mb": computedInt("The share less the system reserve: the memory workloads can be given in total."),
			"cpu_burst":               schema.BoolAttribute{MarkdownDescription: "Whether services on the machine may use its idle CPU beyond their size.", Computed: true},
			"offsite_backups":         schema.BoolAttribute{MarkdownDescription: "Whether volumes on the machine get nightly off-site archives.", Computed: true},
			"gpu_name":                dsComputedString("Graphics card the agent found, such as `NVIDIA GeForce RTX 4070`, or null."),
			"last_heartbeat_at":       dsComputedString("When the agent last reported in (RFC 3339)."),
			"agent_build":             dsComputedString("How the agent compares with the current release: `current`, `behind`, `from-source` or `unknown`."),
			"service_count":           computedInt("Services placed on the machine."),
			"database_count":          computedInt("Databases placed on the machine."),
			"dev_box_count":           computedInt("Dev boxes placed on the machine."),
		},
	}
}

func dsComputedString(desc string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
}

func (d *machineDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")),
	}
}

func (d *machineDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureDataSource(req, resp)
}

func (d *machineDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m machineModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	machines, err := listMachines(ctx, d.data)
	if err != nil {
		resp.Diagnostics.AddError("Failed to list machines", err.Error())
		return
	}
	found, err := findMachine(machines, m.ID, m.Name)
	if err != nil {
		resp.Diagnostics.AddError("Machine not found", err.Error())
		return
	}
	setMachineModel(&m, found)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// findMachine picks the machine with this id, or the one with this name.
func findMachine(machines []apiMachine, id, name types.String) (*apiMachine, error) {
	var matches []*apiMachine
	for i := range machines {
		mc := &machines[i]
		if known(id) && idString(mc.ID).Equal(id) {
			return mc, nil
		}
		if known(name) && (strings.EqualFold(mc.Name, name.ValueString()) || strings.EqualFold(mc.Hostname, name.ValueString())) {
			matches = append(matches, mc)
		}
	}
	names := make([]string, 0, len(machines))
	for _, mc := range machines {
		names = append(names, fmt.Sprintf("%s (id %d)", mc.Name, mc.ID))
	}
	available := "the team has no machines of its own"
	if len(names) > 0 {
		available = "the team's machines are: " + strings.Join(names, ", ")
	}
	switch {
	case known(id):
		return nil, fmt.Errorf("no machine with id %s; %s", id.ValueString(), available)
	case len(matches) == 1:
		return matches[0], nil
	case len(matches) == 0:
		return nil, fmt.Errorf("no machine named %q; %s", name.ValueString(), available)
	default:
		return nil, fmt.Errorf("%d machines are named %q; look it up by id instead", len(matches), name.ValueString())
	}
}

func setMachineModel(m *machineModel, mc *apiMachine) {
	m.ID = idString(mc.ID)
	m.Name = types.StringValue(mc.Name)
	m.Hostname = types.StringValue(mc.Hostname)
	m.Status = types.StringValue(mc.Status)
	m.Kind = types.StringValue(mc.Kind)
	m.Enrolled = types.BoolValue(mc.Enrolled)
	m.TotalMemoryMB = optInt64(mc.TotalMemoryMB)
	m.TotalCPUCores = optInt64(mc.TotalCPUCores)
	m.MemorySharePercent = optInt64(mc.MemorySharePercent)
	m.MemoryShareMB = optInt64(mc.MemoryShareMB)
	m.WholeMachineMemoryMB = optInt64(mc.WholeMachineMemoryMB)
	m.CPUBurst = types.BoolValue(mc.CPUBurst != nil && *mc.CPUBurst)
	m.OffsiteBackups = types.BoolValue(mc.OffsiteBackups)
	m.GPUName = types.StringNull()
	if mc.GPU != nil {
		// describeHostGpu: the model, else the vendor's generic name.
		vendors := map[string]string{"nvidia": "NVIDIA graphics card", "amd": "AMD graphics card", "intel": "Intel graphics card"}
		switch {
		case mc.GPU.Name != "":
			m.GPUName = types.StringValue(mc.GPU.Name)
		case vendors[mc.GPU.Vendor] != "":
			m.GPUName = types.StringValue(vendors[mc.GPU.Vendor])
		default:
			m.GPUName = types.StringValue("Graphics card")
		}
	}
	m.LastHeartbeatAt = optString(mc.LastHeartbeatAt)
	m.AgentBuild = types.StringValue(mc.AgentBuild)
	m.ServiceCount = types.Int64Value(mc.Workloads.Services)
	m.DatabaseCount = types.Int64Value(mc.Workloads.Databases)
	m.DevBoxCount = types.Int64Value(mc.Workloads.DevBoxes)
}
