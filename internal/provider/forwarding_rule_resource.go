package provider

import (
	"context"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

var (
	_ resource.ResourceWithConfigure        = (*forwardingRuleResource)(nil)
	_ resource.ResourceWithConfigValidators = (*forwardingRuleResource)(nil)
	_ resource.ResourceWithImportState      = (*forwardingRuleResource)(nil)
	_ resource.ResourceWithValidateConfig   = (*forwardingRuleResource)(nil)
)

type forwardingRuleResource struct {
	data *providerData
}

type forwardingRuleModel struct {
	ID                     types.String          `tfsdk:"id"`
	Name                   types.String          `tfsdk:"name"`
	ConnectionID           types.String          `tfsdk:"connection_id"`
	Enabled                types.Bool            `tfsdk:"enabled"`
	PathPrefix             types.String          `tfsdk:"path_prefix"`
	IncludePipelineFolders types.Bool            `tfsdk:"include_pipeline_folders"`
	S3                     *s3DestinationModel   `tfsdk:"s3"`
	SFTP                   *sftpDestinationModel `tfsdk:"sftp"`
	CreatedAt              types.String          `tfsdk:"created_at"`
}

type s3DestinationModel struct {
	Bucket                   types.String `tfsdk:"bucket"`
	Region                   types.String `tfsdk:"region"`
	Prefix                   types.String `tfsdk:"prefix"`
	AccessKeyID              types.String `tfsdk:"access_key_id"`
	SecretAccessKeyWO        types.String `tfsdk:"secret_access_key_wo"`
	SecretAccessKeyWOVersion types.Int64  `tfsdk:"secret_access_key_wo_version"`
}

type sftpDestinationModel struct {
	Host                 types.String `tfsdk:"host"`
	Port                 types.Int64  `tfsdk:"port"`
	Username             types.String `tfsdk:"username"`
	RemoteDir            types.String `tfsdk:"remote_dir"`
	PasswordWO           types.String `tfsdk:"password_wo"`
	PrivateKeyWO         types.String `tfsdk:"private_key_wo"`
	PassphraseWO         types.String `tfsdk:"passphrase_wo"`
	CredentialsWOVersion types.Int64  `tfsdk:"credentials_wo_version"`
}

func newForwardingRuleResource() resource.Resource { return &forwardingRuleResource{} }

func (r *forwardingRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_forwarding_rule"
}

func (r *forwardingRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = dataFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *forwardingRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	const writeOnlyNote = " It is write-only: it is sent to FileFeed and never stored in the plan or in the state."

	resp.Schema = schema.Schema{
		MarkdownDescription: "Copies each new file of a connection to your own S3 bucket or SFTP server. " +
			"Only files that arrive after the rule is made, or after it is enabled again, are copied.\n\n" +
			"Set one of `s3` and `sftp`. The credentials of both are write-only, so this resource needs Terraform 1.11 or OpenTofu 1.11, or later.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("Id of the rule."),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Name of the rule, at most 100 characters.",
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 100), noOuterSpaces{}},
			},
			"connection_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Id of the hosted SFTP connection to copy from. A change makes a new rule.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"enabled": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
				MarkdownDescription: "Whether the rule copies files. The default is `true`.",
			},
			"path_prefix": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Copy only files whose path starts with this text, for example `inbox/`, with no slash at the start. " +
					"Without it, every file is copied.",
				Validators: []validator.String{
					stringvalidator.UTF8LengthBetween(1, 512),
					stringvalidator.RegexMatches(regexp.MustCompile(`^[^/\\][^\\]*$`), "must not start with a slash or hold a backslash"),
				},
			},
			"include_pipeline_folders": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Copy the input files of pipelines too. The default is `false`.",
			},
			"s3": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "An S3 bucket as the destination.",
				Attributes: map[string]schema.Attribute{
					"bucket": schema.StringAttribute{Required: true, MarkdownDescription: "Name of the bucket."},
					"region": schema.StringAttribute{Required: true, MarkdownDescription: "AWS region of the bucket, for example `eu-central-1`."},
					"prefix": schema.StringAttribute{
						Optional:            true,
						Computed:            true,
						Default:             stringdefault.StaticString(""),
						MarkdownDescription: "Folder in the bucket, for example `filefeed/acme`. The default is the root of the bucket.",
					},
					"access_key_id": schema.StringAttribute{Required: true, MarkdownDescription: "Id of an AWS access key that may write to the bucket."},
					"secret_access_key_wo": schema.StringAttribute{
						Required: true, Sensitive: true, WriteOnly: true,
						MarkdownDescription: "Secret of the access key." + writeOnlyNote,
						Validators:          []validator.String{stringvalidator.LengthBetween(1, 256)},
					},
					"secret_access_key_wo_version": schema.Int64Attribute{
						Required:            true,
						MarkdownDescription: "Number of the secret. Raise it to send a new `secret_access_key_wo`.",
						Validators:          []validator.Int64{int64validator.AtLeast(0)},
					},
				},
			},
			"sftp": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "An SFTP server of yours as the destination. Set one of `password_wo` and `private_key_wo`.",
				Attributes: map[string]schema.Attribute{
					"host": schema.StringAttribute{Required: true, MarkdownDescription: "Host name or address of the server. It must be reachable from the internet."},
					"port": schema.Int64Attribute{
						Optional: true, Computed: true, Default: int64default.StaticInt64(22),
						MarkdownDescription: "Port of the server. The default is `22`.",
						Validators:          []validator.Int64{int64validator.Between(1, 65535)},
					},
					"username": schema.StringAttribute{Required: true, MarkdownDescription: "User name on the server."},
					"remote_dir": schema.StringAttribute{
						Optional: true, Computed: true, Default: stringdefault.StaticString("/"),
						MarkdownDescription: "Folder to write into. The default is `/`.",
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"password_wo": schema.StringAttribute{
						Optional: true, Sensitive: true, WriteOnly: true,
						MarkdownDescription: "Password on the server." + writeOnlyNote,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"private_key_wo": schema.StringAttribute{
						Optional: true, Sensitive: true, WriteOnly: true,
						MarkdownDescription: "SSH private key for the server, in PEM or OpenSSH format." + writeOnlyNote,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"passphrase_wo": schema.StringAttribute{
						Optional: true, Sensitive: true, WriteOnly: true,
						MarkdownDescription: "Passphrase of `private_key_wo`." + writeOnlyNote,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"credentials_wo_version": schema.Int64Attribute{
						Required:            true,
						MarkdownDescription: "Number of the credentials. Raise it to send a new password, key or passphrase.",
						Validators:          []validator.Int64{int64validator.AtLeast(0)},
					},
				},
			},
			"created_at": createdAtAttribute(),
		},
	}
}

func (r *forwardingRuleResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("s3"), path.MatchRoot("sftp")),
	}
}

// ValidateConfig checks the credentials of an SFTP destination. The block is read
// as an object: inside a module it can be a variable that is not known yet.
func (r *forwardingRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var sftp types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("sftp"), &sftp)...)
	if resp.Diagnostics.HasError() || sftp.IsNull() || sftp.IsUnknown() {
		return
	}
	values := sftp.Attributes()
	password, key, passphrase := values["password_wo"], values["private_key_wo"], values["passphrase_wo"]
	if password.IsUnknown() || key.IsUnknown() {
		return
	}
	if password.IsNull() == key.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("sftp"), "The SFTP server needs one way to sign in",
			"Set password_wo or private_key_wo, one of the two.")
		return
	}
	if !passphrase.IsNull() && key.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("sftp").AtName("passphrase_wo"), "There is no key for this passphrase",
			"Set private_key_wo with it, or leave passphrase_wo out.")
	}
}

func (r *forwardingRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan forwardingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := plan.body(ctx, req.Config, true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.data.workspace(ctx, &resp.Diagnostics); resp.Diagnostics.HasError() {
		return
	}
	rule, err := r.data.client.CreateForwardingRule(ctx, body)
	if err != nil {
		addCreateError(&resp.Diagnostics, "Could not create the forwarding rule", err)
		return
	}
	plan.ID = types.StringValue(rule.ID)
	plan.CreatedAt = types.StringValue(rule.CreatedAt)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

func (r *forwardingRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state forwardingRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rule, err := r.data.client.GetForwardingRule(ctx, state.ID.ValueString())
	if err != nil {
		if r.data.gone(ctx, req.Private, client.FeatureForwarding, err, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		} else if !resp.Diagnostics.HasError() {
			addAPIError(&resp.Diagnostics, "Could not read the forwarding rule", err)
		}
		return
	}
	state.setFromAPI(rule, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

func (r *forwardingRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state forwardingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := plan.body(ctx, req.Config, plan.needsSecret(&state), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.data.client.UpdateForwardingRule(ctx, state.ID.ValueString(), body); err != nil {
		addAPIError(&resp.Diagnostics, "Could not change the forwarding rule", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *forwardingRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state forwardingRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.client.DeleteForwardingRule(ctx, state.ID.ValueString())
	if err != nil && !r.data.gone(ctx, req.Private, client.FeatureForwarding, err, &resp.Diagnostics) && !resp.Diagnostics.HasError() {
		addAPIError(&resp.Diagnostics, "Could not delete the forwarding rule", err)
	}
}

func (r *forwardingRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// needsSecret answers whether an update must carry the credentials: a person
// raised the version, or the credentials go to another place. The API never uses
// stored credentials with a new address or account.
func (m *forwardingRuleModel) needsSecret(before *forwardingRuleModel) bool {
	switch {
	case m.S3 != nil && before.S3 != nil:
		return !m.S3.SecretAccessKeyWOVersion.Equal(before.S3.SecretAccessKeyWOVersion) ||
			!m.S3.AccessKeyID.Equal(before.S3.AccessKeyID)
	case m.SFTP != nil && before.SFTP != nil:
		return !m.SFTP.CredentialsWOVersion.Equal(before.SFTP.CredentialsWOVersion) ||
			!m.SFTP.Host.Equal(before.SFTP.Host) ||
			!m.SFTP.Port.Equal(before.SFTP.Port) ||
			!m.SFTP.Username.Equal(before.SFTP.Username)
	default:
		return true
	}
}

func (m *forwardingRuleModel) body(ctx context.Context, config tfsdk.Config, withSecret bool, diags *diag.Diagnostics) client.ForwardingRuleBody {
	secret := func(block, name string) string {
		if !withSecret {
			return ""
		}
		return writeOnly(ctx, config, path.Root(block).AtName(name), diags).ValueString()
	}

	body := client.ForwardingRuleBody{
		Name:                   m.Name.ValueString(),
		ConnectionID:           m.ConnectionID.ValueString(),
		Enabled:                m.Enabled.ValueBool(),
		PathPrefix:             m.PathPrefix.ValueStringPointer(),
		IncludePipelineFolders: m.IncludePipelineFolders.ValueBool(),
	}
	if m.S3 != nil {
		body.DestinationType = client.DestinationS3
		body.S3 = &client.S3Destination{
			Bucket:          m.S3.Bucket.ValueString(),
			Region:          m.S3.Region.ValueString(),
			Prefix:          m.S3.Prefix.ValueString(),
			AccessKeyID:     m.S3.AccessKeyID.ValueString(),
			SecretAccessKey: secret("s3", "secret_access_key_wo"),
		}
	}
	if m.SFTP != nil {
		body.DestinationType = client.DestinationSFTP
		body.SFTP = &client.SFTPDestination{
			Host:       m.SFTP.Host.ValueString(),
			Port:       m.SFTP.Port.ValueInt64(),
			Username:   m.SFTP.Username.ValueString(),
			RemoteDir:  m.SFTP.RemoteDir.ValueString(),
			Password:   secret("sftp", "password_wo"),
			PrivateKey: secret("sftp", "private_key_wo"),
			Passphrase: secret("sftp", "passphrase_wo"),
		}
	}
	return body
}

// setFromAPI puts the answer of the API in the state. The API cleans up paths
// and host names, and a text that means the same is kept as it was written.
func (m *forwardingRuleModel) setFromAPI(rule *client.ForwardingRule, diags *diag.Diagnostics) {
	m.ID = types.StringValue(rule.ID)
	m.Name = types.StringValue(rule.Name)
	m.ConnectionID = types.StringValue(rule.ConnectionID)
	m.Enabled = types.BoolValue(rule.Enabled)
	m.PathPrefix = stringOrNull(rule.PathPrefix)
	m.IncludePipelineFolders = types.BoolValue(rule.IncludePipelineFolders)
	m.CreatedAt = types.StringValue(rule.CreatedAt)

	switch {
	case rule.DestinationType == client.DestinationS3 && rule.S3 != nil:
		if m.S3 == nil {
			m.S3 = &s3DestinationModel{}
		}
		m.S3.Bucket = types.StringValue(rule.S3.Bucket)
		m.S3.Region = types.StringValue(rule.S3.Region)
		m.S3.Prefix = keepIf(m.S3.Prefix, types.StringValue(rule.S3.Prefix), sameFolder)
		m.S3.AccessKeyID = types.StringValue(rule.S3.AccessKeyID)
		m.SFTP = nil
	case rule.DestinationType == client.DestinationSFTP && rule.SFTP != nil:
		if m.SFTP == nil {
			m.SFTP = &sftpDestinationModel{}
		}
		m.SFTP.Host = keepIf(m.SFTP.Host, types.StringValue(rule.SFTP.Host), strings.EqualFold)
		m.SFTP.Port = types.Int64Value(rule.SFTP.Port)
		m.SFTP.Username = types.StringValue(rule.SFTP.Username)
		m.SFTP.RemoteDir = keepIf(m.SFTP.RemoteDir, types.StringValue(rule.SFTP.RemoteDir), sameFolder)
		m.S3 = nil
	default:
		diags.AddError("This provider does not know the destination of the rule",
			"The rule sends files to "+rule.DestinationType+". A newer version of the provider may support it.")
	}
}

var manySlashes = regexp.MustCompile(`/+`)

// sameFolder compares two folders without the slashes around and between names
// that the API adds or removes.
func sameFolder(a, b string) bool {
	clean := func(folder string) string {
		return strings.Trim(manySlashes.ReplaceAllString(strings.TrimSpace(folder), "/"), "/")
	}
	return clean(a) == clean(b)
}
