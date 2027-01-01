package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func init() { registerResource(NewServiceResource) }

var (
	_ resource.Resource                   = &serviceResource{}
	_ resource.ResourceWithImportState    = &serviceResource{}
	_ resource.ResourceWithValidateConfig = &serviceResource{}
)

// NewServiceResource is the hoststack_service resource.
func NewServiceResource() resource.Resource { return &serviceResource{} }

type serviceResource struct{ data *ProviderData }

var (
	serviceTypes     = []string{"web_service", "private_service", "worker", "cron_job", "static_site"}
	serviceSizes     = []string{"pico", "nano", "micro", "small", "standard", "large", "xlarge", "pro_standard", "pro_large"}
	cpuBurstModes    = []string{"inherit", "allow", "strict"}
	edgeProxies      = []string{"none", "cloudflare", "bunny"}
	wafModes         = []string{"off", "detect", "block"}
	shieldModes      = []string{"off", "auto", "on"}
	aiCrawlerModes   = []string{"allow", "block_training", "block"}
	deployStrategies = []string{"rolling", "recreate"}
	restartPolicies  = []string{"always", "on-failure", "no"}
)

var gitAuthAttrTypes = map[string]attr.Type{"username": types.StringType, "token": types.StringType}

type serviceModel struct {
	ID            types.String `tfsdk:"id"`
	PublicID      types.String `tfsdk:"public_id"`
	ProjectID     types.String `tfsdk:"project_id"`
	EnvironmentID types.String `tfsdk:"environment_id"`
	Name          types.String `tfsdk:"name"`
	Type          types.String `tfsdk:"type"`
	Slug          types.String `tfsdk:"slug"`
	Status        types.String `tfsdk:"status"`
	InternalURL   types.String `tfsdk:"internal_url"`

	// Source and build.
	GithubRepo          types.String `tfsdk:"github_repo"`
	GitRepoURL          types.String `tfsdk:"git_repo_url"`
	GitAuth             types.Object `tfsdk:"git_auth"`
	DockerImage         types.String `tfsdk:"docker_image"`
	Branch              types.String `tfsdk:"branch"`
	RootDirectory       types.String `tfsdk:"root_directory"`
	DockerfilePath      types.String `tfsdk:"dockerfile_path"`
	Runtime             types.String `tfsdk:"runtime"`
	InstallCommand      types.String `tfsdk:"install_command"`
	BuildCommand        types.String `tfsdk:"build_command"`
	StartCommand        types.String `tfsdk:"start_command"`
	Multistage          types.Bool   `tfsdk:"multistage"`
	PublishPath         types.String `tfsdk:"publish_path"`
	CronSchedule        types.String `tfsdk:"cron_schedule"`
	AutoDeploy          types.Bool   `tfsdk:"auto_deploy"`
	PullRequestPreviews types.Bool   `tfsdk:"pull_request_previews"`
	Plan                types.String `tfsdk:"plan"`
	MachineID           types.String `tfsdk:"machine_id"`
	TemplateID          types.String `tfsdk:"template_id"`
	CPUBurst            types.String `tfsdk:"cpu_burst"`

	// Runtime config (/config).
	RegistryUsername             types.String `tfsdk:"registry_username"`
	RegistryPassword             types.String `tfsdk:"registry_password"`
	Port                         types.Int64  `tfsdk:"port"`
	Protocol                     types.String `tfsdk:"protocol"`
	HealthCheckPath              types.String `tfsdk:"health_check_path"`
	HealthCheckEnabled           types.Bool   `tfsdk:"health_check_enabled"`
	HealthCheckInterval          types.Int64  `tfsdk:"health_check_interval"`
	HealthCheckTimeout           types.Int64  `tfsdk:"health_check_timeout"`
	HealthCheckGracePeriod       types.Int64  `tfsdk:"health_check_grace_period"`
	DeployStrategy               types.String `tfsdk:"deploy_strategy"`
	RestartPolicy                types.String `tfsdk:"restart_policy"`
	StopGracePeriod              types.Int64  `tfsdk:"stop_grace_period"`
	PreDeployCommand             types.String `tfsdk:"pre_deploy_command"`
	MinInstances                 types.Int64  `tfsdk:"min_instances"`
	MaxInstances                 types.Int64  `tfsdk:"max_instances"`
	ScaleCPUThreshold            types.Int64  `tfsdk:"scale_cpu_threshold"`
	ScaleMemoryThreshold         types.Int64  `tfsdk:"scale_memory_threshold"`
	ScaleRequestsPerSecThreshold types.Int64  `tfsdk:"scale_requests_per_sec_threshold"`
	AllowSearchIndexing          types.Bool   `tfsdk:"allow_search_indexing"`
	EdgeRateLimitRPS             types.Int64  `tfsdk:"edge_rate_limit_rps"`
	EdgeConcurrencyLimit         types.Int64  `tfsdk:"edge_concurrency_limit"`
	EdgeProxy                    types.String `tfsdk:"edge_proxy"`
	EdgeProxyOriginLock          types.Bool   `tfsdk:"edge_proxy_origin_lock"`
	EdgeProxyLockPlatformURL     types.Bool   `tfsdk:"edge_proxy_lock_platform_url"`
	WafMode                      types.String `tfsdk:"waf_mode"`
	WafParanoia                  types.Int64  `tfsdk:"waf_paranoia"`
	WafDisabledRules             types.Set    `tfsdk:"waf_disabled_rules"`
	ShieldMode                   types.String `tfsdk:"shield_mode"`
	ShieldExemptPaths            types.Set    `tfsdk:"shield_exempt_paths"`
	AICrawlers                   types.String `tfsdk:"ai_crawlers"`
	BuildTimeoutSeconds          types.Int64  `tfsdk:"build_timeout_seconds"`
}

type apiGitAuthStatus struct {
	Username *string `json:"username"`
	Host     string  `json:"host"`
}

type apiService struct {
	ID            int64   `json:"id"`
	PublicID      string  `json:"publicId"`
	ProjectID     int64   `json:"projectId"`
	EnvironmentID int64   `json:"environmentId"`
	Name          string  `json:"name"`
	Slug          string  `json:"slug"`
	Type          string  `json:"type"`
	Status        string  `json:"status"`
	GitRepoURL    *string `json:"gitRepoUrl"`
	Branch        string  `json:"branch"`
	RootDirectory string  `json:"rootDirectory"`
	AutoDeploy    bool    `json:"autoDeploy"`
	// Absent from an API older than the setting, where previews are always on.
	PullRequestPreviews *bool             `json:"pullRequestPreviews"`
	PinnedServerID      *int64            `json:"pinnedServerId"`
	InstallCommand      *string           `json:"installCommand"`
	BuildCommand        *string           `json:"buildCommand"`
	StartCommand        *string           `json:"startCommand"`
	DockerfilePath      *string           `json:"dockerfilePath"`
	Runtime             *string           `json:"runtime"`
	Multistage          bool              `json:"multistage"`
	Plan                string            `json:"plan"`
	HealthCheckPath     *string           `json:"healthCheckPath"`
	CronSchedule        *string           `json:"cronSchedule"`
	PublishPath         *string           `json:"publishPath"`
	InternalURL         *string           `json:"internalUrl"`
	RepoProvider        string            `json:"repoProvider"`
	RepoFullName        string            `json:"repoFullName"`
	GitAuth             *apiGitAuthStatus `json:"gitAuth"`
}

type apiServiceConfig struct {
	DockerImage                  *string  `json:"dockerImage"`
	RegistryUsername             *string  `json:"registryUsername"`
	RegistryPassword             *string  `json:"registryPassword"`
	Port                         int64    `json:"port"`
	Protocol                     string   `json:"protocol"`
	HealthCheckEnabled           bool     `json:"healthCheckEnabled"`
	AllowSearchIndexing          bool     `json:"allowSearchIndexing"`
	EdgeRateLimitRps             *int64   `json:"edgeRateLimitRps"`
	EdgeProxy                    string   `json:"edgeProxy"`
	EdgeProxyOriginLock          bool     `json:"edgeProxyOriginLock"`
	EdgeProxyLockPlatformURL     bool     `json:"edgeProxyLockPlatformUrl"`
	EdgeConcurrencyLimit         *int64   `json:"edgeConcurrencyLimit"`
	WafMode                      string   `json:"wafMode"`
	WafParanoia                  int64    `json:"wafParanoia"`
	WafDisabledRules             []int64  `json:"wafDisabledRules"`
	ShieldMode                   string   `json:"shieldMode"`
	ShieldExemptPaths            []string `json:"shieldExemptPaths"`
	AICrawlers                   string   `json:"aiCrawlers"`
	HealthCheckInterval          int64    `json:"healthCheckInterval"`
	HealthCheckTimeout           int64    `json:"healthCheckTimeout"`
	HealthCheckGracePeriodSec    int64    `json:"healthCheckGracePeriodSec"`
	PreDeployCommand             *string  `json:"preDeployCommand"`
	DeployStrategy               string   `json:"deployStrategy"`
	StopGracePeriodSec           int64    `json:"stopGracePeriodSec"`
	RestartPolicy                string   `json:"restartPolicy"`
	MinInstances                 int64    `json:"minInstances"`
	MaxInstances                 int64    `json:"maxInstances"`
	ScaleCPUThreshold            int64    `json:"scaleCpuThreshold"`
	ScaleMemoryThreshold         int64    `json:"scaleMemoryThreshold"`
	ScaleRequestsPerSecThreshold *int64   `json:"scaleRequestsPerSecThreshold"`
	BuildTimeoutSeconds          *int64   `json:"buildTimeoutSeconds"`
	CPUBurstMode                 string   `json:"cpuBurstMode"`
}

func (r *serviceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service"
}

// Schema building blocks. Every server-defaulted value is Optional+Computed
// with UseStateForUnknown, so leaving it out of the configuration keeps
// whatever the service has and never shows as a change.

func computedString(desc string, mods ...planmodifier.String) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: desc, Computed: true, PlanModifiers: mods}
}

func defaultedString(desc string, v ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: desc, Optional: true, Computed: true, Validators: v,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func defaultedInt(desc string, v ...validator.Int64) schema.Int64Attribute {
	return schema.Int64Attribute{
		MarkdownDescription: desc, Optional: true, Computed: true, Validators: v,
		PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
	}
}

func defaultedBool(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{
		MarkdownDescription: desc, Optional: true, Computed: true,
		PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
	}
}

func optionalString(desc string, v ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: desc, Optional: true, Validators: v}
}

func optionalInt(desc string, v ...validator.Int64) schema.Int64Attribute {
	return schema.Int64Attribute{MarkdownDescription: desc, Optional: true, Validators: v}
}

const nextDeploy = " Applies on the next deploy."

func (r *serviceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	sourceConflicts := func(self string) validator.String {
		others := []path.Expression{}
		for _, a := range []string{"github_repo", "git_repo_url", "docker_image"} {
			if a != self {
				others = append(others, path.MatchRoot(a))
			}
		}
		return stringvalidator.ConflictsWith(others...)
	}
	maxLen := func(n int) validator.String { return stringvalidator.LengthAtMost(n) }

	resp.Schema = schema.Schema{
		MarkdownDescription: "A HostStack service: a web service, private service, background worker, cron job or static site.\n\n" +
			"A service deploys from **one** source: a connected GitHub repository (`github_repo`), any https Git URL " +
			"(`git_repo_url`, with `git_auth` for a private one), or a prebuilt container image (`docker_image`). " +
			"Switching between kinds of source replaces the service; changing the value within one kind updates it in place.\n\n" +
			"When `auto_deploy` is on and the service has a source, creating it starts the first deploy. Variables " +
			"(`hoststack_env_var`) and links (`hoststack_service_link`) are separate resources, created after the service, " +
			"so they reach the running service on its next deploy — for an app that cannot start without them, set " +
			"`auto_deploy = false` and deploy once everything is in place.\n\n" +
			"Every setting below that is not given keeps the value HostStack chose, and is never reported as a change.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Numeric service id."),
			"public_id":  publicIDAttribute("Public service id (`svc_…`)."),
			"project_id": parentIDAttribute("Project the service belongs to. Changing it replaces the service."),
			"environment_id": schema.StringAttribute{
				MarkdownDescription: "Environment of the project to run in. Defaults to the project's default (`Production`) environment. " +
					"Changing it **moves** the service in place — it keeps its id, variables, domains, volumes and deploy history — " +
					"and redeploys the current image so the new environment's shared variables and network name take effect. " +
					"Database links that only work inside the old environment are removed by the move (with a warning).",
				Optional:      true,
				Computed:      true,
				Validators:    numericIDValidators(),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Service name (1–100 characters), unique within its environment. Renaming also changes `slug`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "One of `web_service`, `private_service`, `worker`, `cron_job`, `static_site`. Changing it replaces the service.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(serviceTypes...)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"slug":         computedString("URL-safe name derived from `name`.", useStateUnless("name")),
			"status":       computedString("Current status (`not_deployed`, `deploying`, `live`, `failed`, `suspended`, …)."),
			"internal_url": computedString("The service's platform hostname (`<slug>-<suffix>.hoststack.page`).", stringplanmodifier.UseStateForUnknown()),

			"github_repo": schema.StringAttribute{
				MarkdownDescription: "Connected GitHub repository to build from, as `owner/name`. The repository must be reachable by the team's " +
					"HostStack GitHub App. Conflicts with `git_repo_url` and `docker_image`; pointing at another repository applies on the next deploy.",
				Optional: true,
				Validators: []validator.String{sourceConflicts("github_repo"), stringvalidator.LengthBetween(1, 255),
					stringvalidator.RegexMatches(regexpOwnerName, "must be `owner/name`")},
				PlanModifiers: []planmodifier.String{requiresReplaceIfPresenceChanges("Adding or removing a repository source replaces the service.")},
			},
			"git_repo_url": schema.StringAttribute{
				MarkdownDescription: "Any https Git URL to build from (Codeberg, Forgejo, Gitea, GitLab, self-hosted…), without credentials in it. " +
					"For a private repository add `git_auth`. Conflicts with `github_repo` and `docker_image`; a new URL applies on the next deploy.",
				Optional: true,
				Validators: []validator.String{sourceConflicts("git_repo_url"), stringvalidator.LengthBetween(1, 2048),
					stringvalidator.RegexMatches(regexpHTTPS, "must be an https:// URL")},
				PlanModifiers: []planmodifier.String{requiresReplaceIfPresenceChanges("Adding or removing a Git URL source replaces the service.")},
			},
			"git_auth": schema.SingleNestedAttribute{
				MarkdownDescription: "Credentials for a private `git_repo_url`. Stored encrypted and never read back, so a token changed " +
					"outside Terraform is not detected. Private Git URLs are for paying teams (the API answers 402 otherwise). " +
					"Removing the block removes the stored token.",
				Optional: true,
				Attributes: map[string]schema.Attribute{
					"username": schema.StringAttribute{
						MarkdownDescription: "Basic-auth username sent with the token (no spaces or colons). Defaults to `oauth2`, which most hosts accept.",
						Optional:            true,
						Validators: []validator.String{stringvalidator.LengthBetween(1, 256),
							stringvalidator.RegexMatches(regexpGitUser, "must not contain spaces or colons")},
					},
					"token": schema.StringAttribute{
						MarkdownDescription: "Access token (printable ASCII, no spaces). Write-only.",
						Required:            true,
						Sensitive:           true,
						Validators: []validator.String{stringvalidator.LengthBetween(1, 1024),
							stringvalidator.RegexMatches(regexpGitToken, "must be printable ASCII with no spaces")},
					},
				},
			},
			"docker_image": schema.StringAttribute{
				MarkdownDescription: "Prebuilt image to run instead of building from source, e.g. `nginx:1.27` or `ghcr.io/acme/api:1.4`. " +
					"Set `port` to the port the image listens on. Conflicts with `github_repo` and `git_repo_url`; a new tag applies on the next deploy.",
				Optional:      true,
				Validators:    []validator.String{sourceConflicts("docker_image"), stringvalidator.LengthBetween(1, 500)},
				PlanModifiers: []planmodifier.String{requiresReplaceIfPresenceChanges("Adding or removing an image source replaces the service.")},
			},
			"registry_username": optionalString("Username for pulling `docker_image` from a private registry."+nextDeploy, maxLen(200)),
			"registry_password": schema.StringAttribute{
				MarkdownDescription: "Password or token for the private registry. Write-only: HostStack never returns it, so a change made outside Terraform is not detected." + nextDeploy,
				Optional:            true,
				Sensitive:           true,
				Validators:          []validator.String{maxLen(500)},
			},
			"branch":                defaultedString("Branch to build and auto-deploy from. Defaults to `main`."+nextDeploy, maxLen(200)),
			"root_directory":        defaultedString("Directory inside the repository to build from (no `..`). Defaults to `/`."+nextDeploy, maxLen(500)),
			"dockerfile_path":       defaultedString("Build from this Dockerfile (relative to `root_directory`) instead of a runtime template. When a repository has a `Dockerfile` at its root and no runtime or commands are given, HostStack picks it up by itself."+nextDeploy, stringvalidator.LengthBetween(1, 500)),
			"runtime":               defaultedString("Language runtime to build with (`node`, `bun`, `python`, `go`, `php`, …). Detected from the repository when not given."+nextDeploy, maxLen(50)),
			"install_command":       optionalString("Command that installs dependencies. Unset uses the runtime's default."+nextDeploy, maxLen(1000)),
			"build_command":         optionalString("Command that builds the app. Unset uses the runtime's default."+nextDeploy, maxLen(1000)),
			"start_command":         optionalString("Command that starts the app. Unset uses the runtime's or image's default."+nextDeploy, maxLen(1000)),
			"multistage":            defaultedBool("Build a slim multi-stage image (recommended for Node and Bun). Defaults to `false`." + nextDeploy),
			"publish_path":          optionalString("For a `static_site`: the build output directory to serve (e.g. `dist`)."+nextDeploy, maxLen(500)),
			"cron_schedule":         optionalString("For a `cron_job`: when to run, as a cron expression (e.g. `0 3 * * *`, UTC).", maxLen(100)),
			"auto_deploy":           defaultedBool("Deploy automatically on every push to `branch`, and start the first deploy when the service is created. Defaults to `true`."),
			"pull_request_previews": defaultedBool("Build a preview of the service for pull requests into its branch, or into a branch no service of the repository deploys from. A preview runs with the service's own secrets and databases, so turn it off on a production service. On GitHub previews also need `auto_deploy`. Defaults to `true`."),
			"plan": defaultedString("Size tier (memory/CPU/disk bracket): `pico`, `nano`, `micro`, `small`, `standard`, `large`, `xlarge`, `pro_standard`, `pro_large`. "+
				"Defaults to `micro`. A resize applies live to the running container where possible; more disk arrives on the next recreate.",
				stringvalidator.OneOf(serviceSizes...)),
			"machine_id": schema.StringAttribute{
				MarkdownDescription: "Run on one of the team's own enrolled machines (`hoststack_machine` / bring-your-own hardware) instead of HostStack compute. " +
					"Pinned at creation: changing it replaces the service. Computed from the service's placement when not given.",
				Optional:      true,
				Computed:      true,
				Validators:    numericIDValidators(),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"template_id": schema.StringAttribute{
				MarkdownDescription: "Quickstart template to create the service from (it may add volumes, generated secrets and a database). " +
					"Only used at creation, never read back; changing it replaces the service.",
				Optional:      true,
				Validators:    []validator.String{stringvalidator.LengthBetween(1, 64)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"cpu_burst": defaultedString("On your own machines, whether this service may use idle CPU beyond its size: `inherit` (follow the machine's setting, the default), "+
				"`allow` or `strict`. Has no effect on HostStack hardware, where a service always gets exactly its size's CPU. Applies live.",
				stringvalidator.OneOf(cpuBurstModes...)),

			"port":     defaultedInt("Port the app listens on. Defaults to `3000`, which is also injected as `$PORT` — set it for an image that listens elsewhere."+nextDeploy, int64validator.Between(1, 65535)),
			"protocol": defaultedString("`http` (default) or `tcp`."+nextDeploy, stringvalidator.OneOf("http", "tcp")),
			"health_check_path": optionalString("HTTP path the platform checks before sending traffic to a new deploy (e.g. `/health`). "+
				"Unset checks that the port accepts connections."+nextDeploy, maxLen(500)),
			"health_check_enabled":      defaultedBool("Whether deploys wait for the health check. Defaults to `true`." + nextDeploy),
			"health_check_interval":     defaultedInt("Seconds between health checks (5–300). Defaults to `30`."+nextDeploy, int64validator.Between(5, 300)),
			"health_check_timeout":      defaultedInt("Seconds before a health check counts as failed (1–60). Defaults to `5`."+nextDeploy, int64validator.Between(1, 60)),
			"health_check_grace_period": defaultedInt("Seconds a new container may take to become healthy (1–1800). Defaults to `120`."+nextDeploy, int64validator.Between(1, 1800)),
			"deploy_strategy": defaultedString("`rolling` (default: start the new container, switch traffic, then stop the old one — zero downtime) or "+
				"`recreate` (stop first; use it for anything holding an exclusive lock on a volume, such as an embedded database)."+nextDeploy,
				stringvalidator.OneOf(deployStrategies...)),
			"restart_policy":     defaultedString("`always` (default), `on-failure` or `no`."+nextDeploy, stringvalidator.OneOf(restartPolicies...)),
			"stop_grace_period":  defaultedInt("Seconds between SIGTERM and SIGKILL when a container is stopped (1–300). Defaults to `30`."+nextDeploy, int64validator.Between(1, 300)),
			"pre_deploy_command": optionalString("Command run once before each deploy goes live, e.g. database migrations."+nextDeploy, maxLen(1000)),
			"min_instances":      defaultedInt("Fewest replicas (0–50). Defaults to `1`. Applies live; extra replicas are billed.", int64validator.Between(0, 50)),
			"max_instances":      defaultedInt("Most replicas the autoscaler may run (1–50). Defaults to `1`. Applies live.", int64validator.Between(1, 50)),
			"scale_cpu_threshold": defaultedInt("Average CPU percentage that adds a replica (10–100). Defaults to `80`. Applies live.",
				int64validator.Between(10, 100)),
			"scale_memory_threshold": defaultedInt("Average memory percentage that adds a replica (10–100). Defaults to `80`. Applies live.",
				int64validator.Between(10, 100)),
			"scale_requests_per_sec_threshold": optionalInt("Requests per second per replica that adds a replica (1–10000). Unset scales on CPU and memory only. Applies live.",
				int64validator.Between(1, 10000)),
			"allow_search_indexing": defaultedBool("Let search engines index the free `*.hoststack.page` URL. Defaults to `false`; custom domains are always indexable." + nextDeploy),
			"edge_rate_limit_rps": optionalInt("Edge rate limit in requests per second per client IP (10–5000, burst twice that). Unset uses the platform default (100)."+nextDeploy,
				int64validator.Between(10, 5000)),
			"edge_concurrency_limit": optionalInt("Most requests one hostname may have in flight at the edge (32–2048; open WebSockets and SSE count). Unset uses the default (512)."+nextDeploy,
				int64validator.Between(32, 2048)),
			"edge_proxy": defaultedString("The CDN this service's custom domains sit behind — `none` (default), `cloudflare` or `bunny` — so rate limits count real visitors. "+
				"Setting `none` also turns `edge_proxy_origin_lock` and `edge_proxy_lock_platform_url` off."+nextDeploy, stringvalidator.OneOf(edgeProxies...)),
			"edge_proxy_origin_lock": defaultedBool("With `edge_proxy` set, refuse custom-domain connections that do not come from that CDN. Turn on only once DNS is proxied. Defaults to `false`." + nextDeploy),
			"edge_proxy_lock_platform_url": defaultedBool("With `edge_proxy` set, the `*.hoststack.page` platform URL also refuses connections that do not come from that CDN. " +
				"Use it when the CDN's origin is the platform URL; you lose direct access to that URL too, and uptime checks use the custom domain. Defaults to `false`." + nextDeploy),
			"waf_mode": defaultedString("Web application firewall (OWASP Core Rule Set): `off` (default), `detect` (log only) or `block` (refuse with 403)."+nextDeploy,
				stringvalidator.OneOf(wafModes...)),
			"waf_paranoia": defaultedInt("Core Rule Set paranoia level: `1` (default) or `2` (stricter, more false positives)."+nextDeploy, int64validator.Between(1, 2)),
			"waf_disabled_rules": schema.SetAttribute{
				MarkdownDescription: "Core Rule Set rule ids to switch off for this service (false positives), at most 100." + nextDeploy,
				ElementType:         types.Int64Type,
				Optional:            true,
				Computed:            true,
				Validators: []validator.Set{setvalidator.SizeAtMost(100),
					setvalidator.ValueInt64sAre(int64validator.Between(1, 99_999_999))},
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"shield_mode": defaultedString("HostStack Shield attack mode: `off`, `auto` (default — engages by itself under a flood) or `on`."+nextDeploy,
				stringvalidator.OneOf(shieldModes...)),
			"shield_exempt_paths": schema.SetAttribute{
				MarkdownDescription: "Paths that never see the Shield challenge: `/exact` or `/prefix/*` (e.g. `/api/webhooks/*`), at most 20." + nextDeploy,
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Validators: []validator.Set{setvalidator.SizeAtMost(20),
					setvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, 201),
						stringvalidator.RegexMatches(regexpExemptPath, "must start with / and may end in *"))},
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"ai_crawlers": defaultedString("AI crawler policy: `allow` (default), `block_training` (refuse crawlers collecting training data) or `block` (also refuse AI search crawlers)."+nextDeploy,
				stringvalidator.OneOf(aiCrawlerModes...)),
			"build_timeout_seconds": optionalInt("Build timeout in seconds (60–1800). Unset uses the plan default (typically 600)."+nextDeploy,
				int64validator.Between(60, 1800)),
		},
	}
}

func (r *serviceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m serviceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !m.GitAuth.IsNull() && !m.GitAuth.IsUnknown() && m.GitRepoURL.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("git_auth"), "git_auth needs git_repo_url",
			"Repository credentials apply only to a service that builds from a Git URL.")
	}
	if known(m.Type) && m.Type.ValueString() == "cron_job" && m.CronSchedule.IsNull() {
		resp.Diagnostics.AddAttributeWarning(path.Root("cron_schedule"), "cron_job without cron_schedule",
			"A cron job runs on its cron_schedule; without one it never runs.")
	}
}

func (r *serviceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureResource(req, resp)
}

// serviceUpdateBody is the PATCH /api/services body: every service-row field
// whose planned value differs from state. Used for create follow-ups too,
// with an empty state.
func serviceUpdateBody(plan, state *serviceModel) map[string]any {
	b := map[string]any{}
	str := func(key string, p, s types.String) {
		if changed(p, s) && !p.IsNull() {
			b[key] = p.ValueString()
		}
	}
	nullable := func(key string, p, s types.String) {
		if changed(p, s) {
			b[key] = nullableString(p)
		}
	}
	boolean := func(key string, p, s types.Bool) {
		if changed(p, s) && !p.IsNull() {
			b[key] = p.ValueBool()
		}
	}
	str("name", plan.Name, state.Name)
	str("branch", plan.Branch, state.Branch)
	str("rootDirectory", plan.RootDirectory, state.RootDirectory)
	boolean("autoDeploy", plan.AutoDeploy, state.AutoDeploy)
	boolean("pullRequestPreviews", plan.PullRequestPreviews, state.PullRequestPreviews)
	nullable("installCommand", plan.InstallCommand, state.InstallCommand)
	nullable("buildCommand", plan.BuildCommand, state.BuildCommand)
	nullable("startCommand", plan.StartCommand, state.StartCommand)
	nullable("dockerfilePath", plan.DockerfilePath, state.DockerfilePath)
	boolean("multistage", plan.Multistage, state.Multistage)
	nullable("healthCheckPath", plan.HealthCheckPath, state.HealthCheckPath)
	nullable("cronSchedule", plan.CronSchedule, state.CronSchedule)
	nullable("publishPath", plan.PublishPath, state.PublishPath)
	str("runtime", plan.Runtime, state.Runtime)
	str("plan", plan.Plan, state.Plan)
	if changed(plan.GithubRepo, state.GithubRepo) && !plan.GithubRepo.IsNull() &&
		!strings.EqualFold(plan.GithubRepo.ValueString(), state.GithubRepo.ValueString()) {
		b["githubRepo"] = plan.GithubRepo.ValueString()
	}
	str("gitRepoUrl", plan.GitRepoURL, state.GitRepoURL)
	if changed(plan.GitAuth, state.GitAuth) || (changed(plan.GitRepoURL, state.GitRepoURL) && known(plan.GitAuth)) {
		// A new URL on another host drops a stored token unless it is sent again.
		b["gitAuth"] = gitAuthBody(plan.GitAuth)
	}
	return b
}

func gitAuthBody(v types.Object) any {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	attrs := v.Attributes()
	out := map[string]any{}
	if t, ok := attrs["token"].(types.String); ok && known(t) {
		out["token"] = t.ValueString()
	}
	if u, ok := attrs["username"].(types.String); ok && !u.IsUnknown() {
		out["username"] = nullableString(u)
	}
	return out
}

// serviceConfigBody is the PATCH /config body: every runtime setting whose
// planned value differs from state.
func serviceConfigBody(ctx context.Context, plan, state *serviceModel, diags *diag.Diagnostics) map[string]any {
	b := map[string]any{}
	str := func(key string, p, s types.String) {
		if changed(p, s) && !p.IsNull() {
			b[key] = p.ValueString()
		}
	}
	nullStr := func(key string, p, s types.String) {
		if changed(p, s) {
			b[key] = nullableString(p)
		}
	}
	num := func(key string, p, s types.Int64) {
		if changed(p, s) && !p.IsNull() {
			b[key] = p.ValueInt64()
		}
	}
	nullNum := func(key string, p, s types.Int64) {
		if changed(p, s) {
			b[key] = nullableInt64(p)
		}
	}
	boolean := func(key string, p, s types.Bool) {
		if changed(p, s) && !p.IsNull() {
			b[key] = p.ValueBool()
		}
	}
	nullStr("dockerImage", plan.DockerImage, state.DockerImage)
	nullStr("registryUsername", plan.RegistryUsername, state.RegistryUsername)
	nullStr("registryPassword", plan.RegistryPassword, state.RegistryPassword)
	// The API does not carry a stored login to another registry. The login in the
	// configuration is the one meant for the new image, so it goes along with it.
	if changed(plan.DockerImage, state.DockerImage) && known(plan.DockerImage) &&
		known(plan.RegistryUsername) && known(plan.RegistryPassword) {
		b["registryUsername"] = plan.RegistryUsername.ValueString()
		b["registryPassword"] = plan.RegistryPassword.ValueString()
	}
	num("port", plan.Port, state.Port)
	str("protocol", plan.Protocol, state.Protocol)
	boolean("healthCheckEnabled", plan.HealthCheckEnabled, state.HealthCheckEnabled)
	num("healthCheckInterval", plan.HealthCheckInterval, state.HealthCheckInterval)
	num("healthCheckTimeout", plan.HealthCheckTimeout, state.HealthCheckTimeout)
	num("healthCheckGracePeriodSec", plan.HealthCheckGracePeriod, state.HealthCheckGracePeriod)
	str("deployStrategy", plan.DeployStrategy, state.DeployStrategy)
	str("restartPolicy", plan.RestartPolicy, state.RestartPolicy)
	num("stopGracePeriodSec", plan.StopGracePeriod, state.StopGracePeriod)
	if changed(plan.PreDeployCommand, state.PreDeployCommand) {
		// Not nullable in the API: an empty string clears it.
		b["preDeployCommand"] = plan.PreDeployCommand.ValueString()
	}
	num("minInstances", plan.MinInstances, state.MinInstances)
	num("maxInstances", plan.MaxInstances, state.MaxInstances)
	num("scaleCpuThreshold", plan.ScaleCPUThreshold, state.ScaleCPUThreshold)
	num("scaleMemoryThreshold", plan.ScaleMemoryThreshold, state.ScaleMemoryThreshold)
	nullNum("scaleRequestsPerSecThreshold", plan.ScaleRequestsPerSecThreshold, state.ScaleRequestsPerSecThreshold)
	boolean("allowSearchIndexing", plan.AllowSearchIndexing, state.AllowSearchIndexing)
	nullNum("edgeRateLimitRps", plan.EdgeRateLimitRPS, state.EdgeRateLimitRPS)
	nullNum("edgeConcurrencyLimit", plan.EdgeConcurrencyLimit, state.EdgeConcurrencyLimit)
	str("edgeProxy", plan.EdgeProxy, state.EdgeProxy)
	boolean("edgeProxyOriginLock", plan.EdgeProxyOriginLock, state.EdgeProxyOriginLock)
	boolean("edgeProxyLockPlatformUrl", plan.EdgeProxyLockPlatformURL, state.EdgeProxyLockPlatformURL)
	str("wafMode", plan.WafMode, state.WafMode)
	num("wafParanoia", plan.WafParanoia, state.WafParanoia)
	if changed(plan.WafDisabledRules, state.WafDisabledRules) {
		b["wafDisabledRules"] = setInt64s(ctx, plan.WafDisabledRules, diags)
	}
	str("shieldMode", plan.ShieldMode, state.ShieldMode)
	if changed(plan.ShieldExemptPaths, state.ShieldExemptPaths) {
		b["shieldExemptPaths"] = setStrings(ctx, plan.ShieldExemptPaths, diags)
	}
	str("aiCrawlers", plan.AICrawlers, state.AICrawlers)
	nullNum("buildTimeoutSeconds", plan.BuildTimeoutSeconds, state.BuildTimeoutSeconds)
	return b
}

func emptyServiceModel() *serviceModel {
	return &serviceModel{
		GitAuth:           types.ObjectNull(gitAuthAttrTypes),
		WafDisabledRules:  types.SetNull(types.Int64Type),
		ShieldExemptPaths: types.SetNull(types.StringType),
	}
}

func (r *serviceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"name":      plan.Name.ValueString(),
		"type":      plan.Type.ValueString(),
		"projectId": parseID(plan.ProjectID, "project_id", &resp.Diagnostics),
	}
	if known(plan.EnvironmentID) {
		body["environmentId"] = parseID(plan.EnvironmentID, "environment_id", &resp.Diagnostics)
	}
	if known(plan.MachineID) {
		body["machineId"] = parseID(plan.MachineID, "machine_id", &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	setStr := func(key string, v types.String) {
		if known(v) {
			body[key] = v.ValueString()
		}
	}
	setStr("githubRepo", plan.GithubRepo)
	setStr("gitRepoUrl", plan.GitRepoURL)
	setStr("dockerImage", plan.DockerImage)
	setStr("branch", plan.Branch)
	setStr("rootDirectory", plan.RootDirectory)
	setStr("dockerfilePath", plan.DockerfilePath)
	setStr("runtime", plan.Runtime)
	setStr("installCommand", plan.InstallCommand)
	setStr("buildCommand", plan.BuildCommand)
	setStr("startCommand", plan.StartCommand)
	setStr("publishPath", plan.PublishPath)
	setStr("cronSchedule", plan.CronSchedule)
	setStr("plan", plan.Plan)
	setStr("templateId", plan.TemplateID)
	if known(plan.PullRequestPreviews) {
		body["pullRequestPreviews"] = plan.PullRequestPreviews.ValueBool()
	}
	if known(plan.Multistage) {
		body["multistage"] = plan.Multistage.ValueBool()
	}
	if known(plan.Port) {
		body["port"] = plan.Port.ValueInt64()
	}
	if known(plan.GitAuth) {
		body["gitAuth"] = gitAuthBody(plan.GitAuth)
	}

	// Settings the create call does not take are written right after it.
	// The first deploy must see them (a private image cannot be pulled without
	// its registry login), so when there are any the API's own create-time
	// deploy is held back and started here once everything is in place.
	empty := emptyServiceModel()
	cfgBody := serviceConfigBody(ctx, &plan, empty, &resp.Diagnostics)
	delete(cfgBody, "port")
	delete(cfgBody, "dockerImage")
	followUp := map[string]any{}
	if known(plan.HealthCheckPath) {
		followUp["healthCheckPath"] = plan.HealthCheckPath.ValueString()
	}
	wantBurst := known(plan.CPUBurst) && plan.CPUBurst.ValueString() != "inherit"
	wantAutoDeploy := !known(plan.AutoDeploy) || plan.AutoDeploy.ValueBool()
	holdDeploy := wantAutoDeploy && (len(cfgBody) > 0 || len(followUp) > 0 || wantBurst)
	body["autoDeploy"] = wantAutoDeploy && !holdDeploy
	if resp.Diagnostics.HasError() {
		return
	}

	var out struct {
		Service apiService `json:"service"`
	}
	if err := r.data.do(ctx, "POST", r.data.teamPath("/api/services/%s"), body, &out); err != nil {
		resp.Diagnostics.AddError("Failed to create service", err.Error())
		return
	}
	plan.ID = idString(out.Service.ID)
	id := plan.ID.ValueString()
	// From here on the service exists: whatever fails, state records it, so
	// Terraform marks it tainted instead of losing track of it.
	defer func() {
		if err := r.load(ctx, &plan); err != nil {
			resp.Diagnostics.AddError("Failed to read service after creating it", err.Error())
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}()

	if len(cfgBody) > 0 {
		if err := r.data.do(ctx, "PATCH", r.data.servicePath(id, "/config"), cfgBody, nil); err != nil {
			resp.Diagnostics.AddError("Failed to configure the new service", err.Error())
			return
		}
	}
	if wantBurst {
		if err := r.data.do(ctx, "PATCH", r.data.servicePath(id, "/cpu-burst"), map[string]any{"cpuBurst": plan.CPUBurst.ValueString()}, nil); err != nil {
			resp.Diagnostics.AddError("Failed to set cpu_burst on the new service", err.Error())
			return
		}
	}
	if holdDeploy {
		followUp["autoDeploy"] = true
	}
	if len(followUp) > 0 {
		if err := r.data.do(ctx, "PATCH", r.data.servicePath(id, ""), followUp, nil); err != nil {
			resp.Diagnostics.AddError("Failed to update the new service", err.Error())
			return
		}
	}
	hasSource := known(plan.DockerImage) || known(plan.GithubRepo) || known(plan.GitRepoURL)
	if holdDeploy && hasSource {
		r.triggerDeploy(ctx, id, plan.Branch, &resp.Diagnostics)
	}
}

// triggerDeploy starts a deploy. A refusal (capacity, rate limit) is a
// warning, not a failure: the service exists and is configured, and the
// API's own create-time deploy treats it the same way.
func (r *serviceResource) triggerDeploy(ctx context.Context, id string, branch types.String, diags *diag.Diagnostics) {
	body := map[string]any{}
	if known(branch) {
		body["branch"] = branch.ValueString()
	}
	if err := r.data.do(ctx, "POST", r.data.servicePath(id, "/deploys"), body, nil); err != nil {
		diags.AddWarning("The service was created but its first deploy did not start",
			"Deploy it from the dashboard, the CLI (`hoststack deploy trigger`) or by pushing to its branch. The API said: "+err.Error())
	}
}

func (r *serviceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.load(ctx, &state); err != nil {
		readFailed(ctx, err, "service", resp)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *serviceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	if changed(plan.EnvironmentID, state.EnvironmentID) {
		if !r.moveEnvironment(ctx, id, plan.EnvironmentID.ValueString(), &resp.Diagnostics) {
			return
		}
	}
	if b := serviceUpdateBody(&plan, &state); len(b) > 0 {
		if err := r.data.do(ctx, "PATCH", r.data.servicePath(id, ""), b, nil); err != nil {
			resp.Diagnostics.AddError("Failed to update service", err.Error())
			return
		}
	}
	if b := serviceConfigBody(ctx, &plan, &state, &resp.Diagnostics); len(b) > 0 {
		if err := r.data.do(ctx, "PATCH", r.data.servicePath(id, "/config"), b, nil); err != nil {
			resp.Diagnostics.AddError("Failed to update service settings", err.Error())
			return
		}
	}
	if changed(plan.CPUBurst, state.CPUBurst) && !plan.CPUBurst.IsNull() {
		if err := r.data.do(ctx, "PATCH", r.data.servicePath(id, "/cpu-burst"), map[string]any{"cpuBurst": plan.CPUBurst.ValueString()}, nil); err != nil {
			resp.Diagnostics.AddError("Failed to update cpu_burst", err.Error())
			return
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.load(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Failed to read service after updating it", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

type moveBlocker struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// moveEnvironment re-parents the service into another environment of its
// project: preview first, so a refusal names its reason and a database link
// the move would drop is reported.
func (r *serviceResource) moveEnvironment(ctx context.Context, id, target string, diags *diag.Diagnostics) bool {
	var preview struct {
		Preview struct {
			CanMove           bool          `json:"canMove"`
			Blockers          []moveBlocker `json:"blockers"`
			DatabasesUnlinked []struct {
				Name string `json:"name"`
			} `json:"databasesUnlinked"`
		} `json:"preview"`
	}
	p := r.data.servicePath(id, "/move-environment") + "?targetEnvironmentId=" + target
	if err := r.data.do(ctx, "GET", p, nil, &preview); err != nil {
		diags.AddAttributeError(path.Root("environment_id"), "Cannot move the service to that environment", err.Error())
		return false
	}
	if !preview.Preview.CanMove {
		reasons := make([]string, 0, len(preview.Preview.Blockers))
		for _, b := range preview.Preview.Blockers {
			reasons = append(reasons, firstNonEmpty(b.Message, b.Code))
		}
		diags.AddAttributeError(path.Root("environment_id"), "Cannot move the service to that environment", strings.Join(reasons, "; "))
		return false
	}
	body := map[string]any{"targetEnvironmentId": parseID(types.StringValue(target), "environment_id", diags)}
	if len(preview.Preview.DatabasesUnlinked) > 0 {
		names := make([]string, 0, len(preview.Preview.DatabasesUnlinked))
		for _, d := range preview.Preview.DatabasesUnlinked {
			names = append(names, d.Name)
		}
		body["unlinkDatabases"] = true
		diags.AddAttributeWarning(path.Root("environment_id"), "Database links removed by the move",
			"Databases can only be linked within one environment, so moving the service unlinked: "+strings.Join(names, ", ")+
				". Link databases from the new environment instead.")
	}
	if diags.HasError() {
		return false
	}
	if err := r.data.do(ctx, "POST", r.data.servicePath(id, "/move-environment"), body, nil); err != nil {
		diags.AddAttributeError(path.Root("environment_id"), "Failed to move the service to another environment", err.Error())
		return false
	}
	return true
}

func (r *serviceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.do(ctx, "DELETE", r.data.servicePath(state.ID.ValueString(), ""), nil, nil)
	deleteFailed(err, "service", &resp.Diagnostics)
}

func (r *serviceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importNumericID(ctx, req, resp, func(publicID string) (int64, error) {
		return lookupPublicID(ctx, r.data, r.data.teamPath("/api/services/%s"), publicID,
			func(o *struct {
				Services []idPair `json:"services"`
			}) []idPair {
				return o.Services
			})
	})
}

func getService(ctx context.Context, d *ProviderData, id string) (*apiService, error) {
	var out struct {
		Service apiService `json:"service"`
	}
	if err := d.do(ctx, "GET", d.servicePath(id, ""), nil, &out); err != nil {
		return nil, err
	}
	return &out.Service, nil
}

// load reads the service row and its runtime config into m. Write-only and
// create-only values (passwords, tokens, template) keep what m holds.
func (r *serviceResource) load(ctx context.Context, m *serviceModel) error {
	id := m.ID.ValueString()
	s, err := getService(ctx, r.data, id)
	if err != nil {
		return err
	}
	var cfg struct {
		Config apiServiceConfig `json:"config"`
	}
	if err := r.data.do(ctx, "GET", r.data.servicePath(id, "/config"), nil, &cfg); err != nil {
		return err
	}
	setServiceModel(m, s, &cfg.Config)
	return nil
}

func setServiceModel(m *serviceModel, s *apiService, c *apiServiceConfig) {
	m.ID = idString(s.ID)
	m.PublicID = types.StringValue(s.PublicID)
	m.ProjectID = idString(s.ProjectID)
	m.EnvironmentID = idString(s.EnvironmentID)
	m.Name = types.StringValue(s.Name)
	m.Type = types.StringValue(s.Type)
	m.Slug = types.StringValue(s.Slug)
	m.Status = types.StringValue(s.Status)
	m.InternalURL = optString(s.InternalURL)

	if s.RepoProvider == "github" && s.RepoFullName != "" {
		// GitHub names are case-insensitive; keep the configured spelling.
		if !(known(m.GithubRepo) && strings.EqualFold(m.GithubRepo.ValueString(), s.RepoFullName)) {
			m.GithubRepo = types.StringValue(s.RepoFullName)
		}
	} else {
		m.GithubRepo = types.StringNull()
	}
	m.GitRepoURL = optStringEmptyNull(s.GitRepoURL)
	if s.GitAuth == nil {
		m.GitAuth = types.ObjectNull(gitAuthAttrTypes)
	} else if known(m.GitAuth) {
		// The token is never returned: keep the configured one, refresh the username.
		attrs := m.GitAuth.Attributes()
		user := types.StringNull()
		if s.GitAuth.Username != nil {
			user = types.StringValue(*s.GitAuth.Username)
		}
		attrs["username"] = user
		m.GitAuth = types.ObjectValueMust(gitAuthAttrTypes, attrs)
	} else {
		m.GitAuth = types.ObjectNull(gitAuthAttrTypes)
	}

	m.Branch = types.StringValue(s.Branch)
	m.RootDirectory = types.StringValue(s.RootDirectory)
	m.DockerfilePath = optStringEmptyNull(s.DockerfilePath)
	m.Runtime = optStringEmptyNull(s.Runtime)
	m.InstallCommand = optString(s.InstallCommand)
	m.BuildCommand = optString(s.BuildCommand)
	m.StartCommand = optString(s.StartCommand)
	m.Multistage = types.BoolValue(s.Multistage)
	m.PublishPath = optString(s.PublishPath)
	m.CronSchedule = optString(s.CronSchedule)
	m.AutoDeploy = types.BoolValue(s.AutoDeploy)
	m.PullRequestPreviews = types.BoolValue(s.PullRequestPreviews == nil || *s.PullRequestPreviews)
	m.Plan = types.StringValue(s.Plan)
	m.MachineID = optIDString(s.PinnedServerID)
	m.HealthCheckPath = optString(s.HealthCheckPath)

	m.DockerImage = optStringEmptyNull(c.DockerImage)
	m.RegistryUsername = optString(c.RegistryUsername)
	if c.RegistryPassword == nil {
		m.RegistryPassword = types.StringNull()
	} else if m.RegistryPassword.IsUnknown() {
		m.RegistryPassword = types.StringNull()
	}
	m.CPUBurst = types.StringValue(firstNonEmpty(c.CPUBurstMode, "inherit"))
	m.Port = types.Int64Value(c.Port)
	m.Protocol = types.StringValue(c.Protocol)
	m.HealthCheckEnabled = types.BoolValue(c.HealthCheckEnabled)
	m.HealthCheckInterval = types.Int64Value(c.HealthCheckInterval)
	m.HealthCheckTimeout = types.Int64Value(c.HealthCheckTimeout)
	m.HealthCheckGracePeriod = types.Int64Value(c.HealthCheckGracePeriodSec)
	m.DeployStrategy = types.StringValue(c.DeployStrategy)
	m.RestartPolicy = types.StringValue(c.RestartPolicy)
	m.StopGracePeriod = types.Int64Value(c.StopGracePeriodSec)
	m.PreDeployCommand = optStringEmptyNull(c.PreDeployCommand)
	m.MinInstances = types.Int64Value(c.MinInstances)
	m.MaxInstances = types.Int64Value(c.MaxInstances)
	m.ScaleCPUThreshold = types.Int64Value(c.ScaleCPUThreshold)
	m.ScaleMemoryThreshold = types.Int64Value(c.ScaleMemoryThreshold)
	m.ScaleRequestsPerSecThreshold = optInt64(c.ScaleRequestsPerSecThreshold)
	m.AllowSearchIndexing = types.BoolValue(c.AllowSearchIndexing)
	m.EdgeRateLimitRPS = optInt64(c.EdgeRateLimitRps)
	m.EdgeConcurrencyLimit = optInt64(c.EdgeConcurrencyLimit)
	m.EdgeProxy = types.StringValue(c.EdgeProxy)
	m.EdgeProxyOriginLock = types.BoolValue(c.EdgeProxyOriginLock)
	m.EdgeProxyLockPlatformURL = types.BoolValue(c.EdgeProxyLockPlatformURL)
	m.WafMode = types.StringValue(c.WafMode)
	m.WafParanoia = types.Int64Value(c.WafParanoia)
	m.WafDisabledRules = int64Set(c.WafDisabledRules)
	m.ShieldMode = types.StringValue(c.ShieldMode)
	m.ShieldExemptPaths = stringSet(c.ShieldExemptPaths)
	m.AICrawlers = types.StringValue(c.AICrawlers)
	m.BuildTimeoutSeconds = optInt64(c.BuildTimeoutSeconds)
	if m.TemplateID.IsUnknown() {
		m.TemplateID = types.StringNull()
	}
}
