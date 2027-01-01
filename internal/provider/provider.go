// Package provider is the Terraform and OpenTofu provider for FileFeed.
package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

const (
	envAPIKey  = "FILEFEED_API_KEY"
	envBaseURL = "FILEFEED_BASE_URL"

	// The server of every hosted connection on the production API, as
	// https://docs.filefeed.io/automated-flows/addresses-and-keys gives it.
	productionSFTPHost = "sftp.filefeed.io"
	productionSFTPPort = 22
)

var _ provider.Provider = (*filefeedProvider)(nil)

type filefeedProvider struct {
	version string
}

type providerModel struct {
	APIKey  types.String `tfsdk:"api_key"`
	BaseURL types.String `tfsdk:"base_url"`
}

// providerData is what the resources and data sources get from Configure.
type providerData struct {
	client     *client.Client
	production bool
}

// New returns the constructor of the provider for one version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &filefeedProvider{version: version}
	}
}

func (p *filefeedProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "filefeed"
	resp.Version = p.version
}

func (p *filefeedProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Keep the SFTP logins of your clients in code. [FileFeed](https://www.filefeed.io) is hosted SFTP: " +
			"each connection is one login with its own private folder.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				MarkdownDescription: "API key of a workspace admin. You find it in the dashboard, in My Account, then Security Settings. " +
					"The environment variable `" + envAPIKey + "` is read when this is not set.",
			},
			"base_url": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Address of the API. The default is `" + client.DefaultBaseURL + "`. " +
					"The environment variable `" + envBaseURL + "` is read when this is not set.",
			},
		},
	}
}

func (p *filefeedProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.APIKey.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "The API key is not known yet",
			"The provider needs the API key before it can plan. Use a variable or the environment variable "+envAPIKey+", "+
				"not a value that another resource makes in the same run.")
	}
	if config.BaseURL.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("base_url"), "The API address is not known yet",
			"Use a fixed value or the environment variable "+envBaseURL+".")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	apiKey := firstSet(config.APIKey.ValueString(), os.Getenv(envAPIKey))
	if apiKey == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "The FileFeed API key is missing",
			"Set api_key in the provider block, or the environment variable "+envAPIKey+". "+
				"You find the key in the dashboard, in My Account, then Security Settings.")
		return
	}
	baseURL := firstSet(config.BaseURL.ValueString(), os.Getenv(envBaseURL), client.DefaultBaseURL)

	api, err := client.New(baseURL, apiKey, fmt.Sprintf("terraform-provider-filefeed/%s (Terraform %s)", p.version, req.TerraformVersion))
	if err != nil {
		resp.Diagnostics.AddError("The FileFeed provider cannot be configured", sentence(err.Error()))
		return
	}
	data := &providerData{client: api, production: baseURL == client.DefaultBaseURL}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func (p *filefeedProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newConnectionResource,
		newWebhookResource,
		newUploadSubscriptionResource,
		newShareLinkResource,
		newForwardingRuleResource,
	}
}

func (p *filefeedProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newAccountDataSource,
		newConnectionDataSource,
	}
}

func firstSet(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// dataFrom reads what Configure stored. It answers nil before the provider is
// configured, as when Terraform only validates.
func dataFrom(raw any, diags *diag.Diagnostics) *providerData {
	if raw == nil {
		return nil
	}
	data, ok := raw.(*providerData)
	if !ok {
		diags.AddError("The provider is not configured as expected",
			fmt.Sprintf("Got %T. This is a bug in the provider, please report it.", raw))
		return nil
	}
	return data
}
