package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = (*accountDataSource)(nil)

type accountDataSource struct {
	data *providerData
}

type accountModel struct {
	WorkspaceID    types.String          `tfsdk:"workspace_id"`
	WorkspaceName  types.String          `tfsdk:"workspace_name"`
	Subdomain      types.String          `tfsdk:"subdomain"`
	SFTPHost       types.String          `tfsdk:"sftp_host"`
	SFTPPort       types.Int64           `tfsdk:"sftp_port"`
	Plan           types.String          `tfsdk:"plan"`
	Limits         *accountLimitsModel   `tfsdk:"limits"`
	LimitsEnforced types.Bool            `tfsdk:"limits_enforced"`
	Usage          *accountUsageModel    `tfsdk:"usage"`
	Features       *accountFeaturesModel `tfsdk:"features"`
}

type accountLimitsModel struct {
	Connections  types.Int64 `tfsdk:"connections"`
	StorageBytes types.Int64 `tfsdk:"storage_bytes"`
	Webhooks     types.Int64 `tfsdk:"webhooks"`
}

type accountUsageModel struct {
	Connections  types.Int64 `tfsdk:"connections"`
	StorageBytes types.Int64 `tfsdk:"storage_bytes"`
	Webhooks     types.Int64 `tfsdk:"webhooks"`
}

type accountFeaturesModel struct {
	ShareLinks   types.Bool `tfsdk:"share_links"`
	UploadEvents types.Bool `tfsdk:"upload_events"`
	Forwarding   types.Bool `tfsdk:"forwarding"`
	SSHKeys      types.Bool `tfsdk:"ssh_keys"`
}

func newAccountDataSource() datasource.DataSource { return &accountDataSource{} }

func (d *accountDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_account"
}

func (d *accountDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = dataFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *accountDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	text := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: description}
	}
	number := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{Computed: true, MarkdownDescription: description}
	}
	flag := func(description string) schema.BoolAttribute {
		return schema.BoolAttribute{Computed: true, MarkdownDescription: description}
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "The workspace of the API key: where clients connect, the plan with its limits, and what is in use.",
		Attributes: map[string]schema.Attribute{
			"workspace_id":   text("Id of the workspace."),
			"workspace_name": text("Name of the workspace."),
			"subdomain":      text("First part of the address of the dashboard."),
			"sftp_host":      text("SFTP host of every hosted connection. It is null when `base_url` is not the production API."),
			"sftp_port":      number("SFTP port of every hosted connection. It is null when `base_url` is not the production API."),
			"plan":           text("Name of the plan."),
			"limits": schema.SingleNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Limits of the plan. A limit that is not known is null.",
				Attributes: map[string]schema.Attribute{
					"connections":   number("Connections."),
					"storage_bytes": number("Storage in bytes."),
					"webhooks":      number("Webhooks."),
				},
			},
			"limits_enforced": flag("Whether FileFeed refuses a new connection or an upload past the limits."),
			"usage": schema.SingleNestedAttribute{
				Computed:            true,
				MarkdownDescription: "What the workspace uses now.",
				Attributes: map[string]schema.Attribute{
					"connections":   number("Connections."),
					"storage_bytes": number("Storage in bytes, from the last measurement. Null until there was one."),
					"webhooks":      number("Webhooks."),
				},
			},
			"features": schema.SingleNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Features that are on for the workspace.",
				Attributes: map[string]schema.Attribute{
					"share_links":   flag("`filefeed_share_link` can be used."),
					"upload_events": flag("`filefeed_upload_subscription` can be used."),
					"forwarding":    flag("`filefeed_forwarding_rule` can be used."),
					"ssh_keys":      flag("A `filefeed_connection` can have SSH keys and no password."),
				},
			},
		},
	}
}

func (d *accountDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	account, err := d.data.client.GetAccount(ctx)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Could not read the account", err)
		return
	}
	model := accountModel{
		WorkspaceID:    types.StringValue(account.Workspace.ID),
		WorkspaceName:  types.StringValue(account.Workspace.Name),
		Subdomain:      types.StringValue(account.Workspace.Subdomain),
		SFTPHost:       types.StringNull(),
		SFTPPort:       types.Int64Null(),
		Plan:           types.StringValue(account.Plan.Name),
		LimitsEnforced: types.BoolValue(account.LimitsEnforced),
		Limits: &accountLimitsModel{
			Connections:  types.Int64PointerValue(account.Plan.Limits.Connections),
			StorageBytes: types.Int64PointerValue(account.Plan.Limits.StorageBytes),
			Webhooks:     types.Int64PointerValue(account.Plan.Limits.Webhooks),
		},
		Usage: &accountUsageModel{
			Connections:  types.Int64PointerValue(account.Usage.Connections),
			StorageBytes: types.Int64PointerValue(account.Usage.StorageBytes),
			Webhooks:     types.Int64PointerValue(account.Usage.Webhooks),
		},
		Features: &accountFeaturesModel{
			ShareLinks:   types.BoolValue(account.Features.ShareLinks),
			UploadEvents: types.BoolValue(account.Features.ActivityLog),
			Forwarding:   types.BoolValue(account.Features.Forwarding),
			SSHKeys:      types.BoolValue(account.Features.SSHKeys),
		},
	}
	if d.data.client.IsProduction() {
		model.SFTPHost = types.StringValue(productionSFTPHost)
		model.SFTPPort = types.Int64Value(productionSFTPPort)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
