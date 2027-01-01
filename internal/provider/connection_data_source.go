package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

var (
	_ datasource.DataSourceWithConfigure        = (*connectionDataSource)(nil)
	_ datasource.DataSourceWithConfigValidators = (*connectionDataSource)(nil)
)

type connectionDataSource struct {
	data *providerData
}

type connectionDataModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	HostedSFTP    types.Bool   `tfsdk:"hosted_sftp"`
	SSHPublicKeys types.Set    `tfsdk:"ssh_public_keys"`
	IPAllowlist   types.Set    `tfsdk:"ip_allowlist"`
	Username      types.String `tfsdk:"username"`
	Host          types.String `tfsdk:"host"`
	Port          types.Int64  `tfsdk:"port"`
	CreatedAt     types.String `tfsdk:"created_at"`
}

func newConnectionDataSource() datasource.DataSource { return &connectionDataSource{} }

func (d *connectionDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_connection"
}

func (d *connectionDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = dataFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *connectionDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name"))}
}

func (d *connectionDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	const hostedOnly = " It is null when the connection is not a hosted SFTP login."
	resp.Schema = schema.Schema{
		MarkdownDescription: "A connection that exists, found by its name or its id.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Id of the connection. Set this or `name`."},
			"name":        schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Name of the connection, with the same capitals as in the dashboard. Set this or `id`."},
			"hosted_sftp": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether it is a hosted SFTP login. An email inbox and an SFTP server of your own are not."},
			"ssh_public_keys": schema.SetAttribute{
				ElementType: types.StringType, Computed: true,
				MarkdownDescription: "SSH public keys that may sign in." + hostedOnly,
			},
			"ip_allowlist": schema.SetAttribute{
				ElementType: types.StringType, Computed: true,
				MarkdownDescription: "IP addresses and ranges that may sign in. It is null when every address may.",
			},
			"username":   schema.StringAttribute{Computed: true, MarkdownDescription: "User name for the SFTP sign-in." + hostedOnly},
			"host":       schema.StringAttribute{Computed: true, MarkdownDescription: "SFTP host that the client connects to." + hostedOnly},
			"port":       schema.Int64Attribute{Computed: true, MarkdownDescription: "SFTP port that the client connects to." + hostedOnly},
			"created_at": schema.StringAttribute{Computed: true, MarkdownDescription: "When it was created, as an RFC 3339 time."},
		},
	}
}

func (d *connectionDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config connectionDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	connection, err := d.find(ctx, config)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Could not read the connection", err)
		return
	}

	// The resource and the data source read the same fields.
	var resourceModel connectionModel
	model := connectionDataModel{
		ID:            types.StringValue(connection.ID),
		Name:          types.StringValue(connection.Name),
		HostedSFTP:    types.BoolValue(connection.IsHostedSFTP()),
		SSHPublicKeys: types.SetNull(types.StringType),
		IPAllowlist:   ipAllowlistSet(ctx, connection, &resp.Diagnostics),
		CreatedAt:     types.StringValue(connection.CreatedAt),
	}
	if connection.IsHostedSFTP() {
		resourceModel.setComputed(connection)
		model.SSHPublicKeys = publicKeySet(ctx, connection, &resp.Diagnostics)
		model.Username = resourceModel.Username
		model.Host = resourceModel.Host
		model.Port = resourceModel.Port
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (d *connectionDataSource) find(ctx context.Context, config connectionDataModel) (*client.Connection, error) {
	if !config.ID.IsNull() {
		return d.data.client.GetConnection(ctx, config.ID.ValueString())
	}
	connections, err := d.data.client.ListConnections(ctx)
	if err != nil {
		return nil, err
	}
	for i := range connections {
		if connections[i].Name == config.Name.ValueString() {
			return &connections[i], nil
		}
	}
	return nil, fmt.Errorf("the workspace has no connection with the name %q", config.Name.ValueString())
}
