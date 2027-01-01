package provider

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

const maxIPAllowlistEntries = 100

var (
	_ resource.ResourceWithConfigure        = (*connectionResource)(nil)
	_ resource.ResourceWithConfigValidators = (*connectionResource)(nil)
	_ resource.ResourceWithImportState      = (*connectionResource)(nil)
	_ resource.ResourceWithModifyPlan       = (*connectionResource)(nil)
)

type connectionResource struct {
	data *providerData
}

type connectionModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	SSHPublicKeys     types.Set    `tfsdk:"ssh_public_keys"`
	PasswordWO        types.String `tfsdk:"password_wo"`
	PasswordWOVersion types.Int64  `tfsdk:"password_wo_version"`
	IPAllowlist       types.Set    `tfsdk:"ip_allowlist"`
	Username          types.String `tfsdk:"username"`
	Host              types.String `tfsdk:"host"`
	Port              types.Int64  `tfsdk:"port"`
	CreatedAt         types.String `tfsdk:"created_at"`
}

func newConnectionResource() resource.Resource { return &connectionResource{} }

func (r *connectionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_connection"
}

func (r *connectionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = dataFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *connectionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A hosted SFTP login with its own private folder. Your client signs in with `username` at `host` and `port`, " +
			"with an SSH key, a password, or both.\n\n" +
			"FileFeed makes the user name from the name of the connection and the name of the workspace. It stays the same when you rename the connection.\n\n" +
			"To import a login that was made in the dashboard you need its id. The data source `filefeed_connection` finds it by the name. " +
			"FileFeed does not say whether a login has a password. So a password that was set in the dashboard goes on working after an import, " +
			"also when your configuration has SSH keys only. To end it, set `password_wo` to a random value that nobody has, and keep `password_wo` and `password_wo_version` in the configuration.\n\n" +
			"~> **Deleting this resource ends the login at once.** Its share links, forwarding rules and upload subscriptions end with it. " +
			"Download the files you still need before you delete it, and set `prevent_destroy` for a login that a client uses.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("Id of the connection."),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Name of the connection, as the dashboard shows it. No other connection of the workspace may have it.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"ssh_public_keys": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				MarkdownDescription: fmt.Sprintf("SSH public keys that may sign in, at most %d. Each entry is the content of a `.pub` file. ", maxSSHPublicKeys) +
					"Supported types: `ssh-ed25519`, `ssh-rsa` (2048 bits or more) and `ecdsa-sha2-nistp256`, `384` and `521`. " +
					"A login needs a key, a password, or both.",
				Validators:    []validator.Set{sshKeysValidator{}},
				PlanModifiers: []planmodifier.Set{keepSameSSHKeys{}},
			},
			"password_wo": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
				MarkdownDescription: "Password of the login. It is write-only: it is sent to FileFeed and never stored in the plan or in the state. " +
					"Needs Terraform 1.11 or OpenTofu 1.11, or later. Set `password_wo_version` with it.",
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"password_wo_version": schema.Int64Attribute{
				Optional: true,
				MarkdownDescription: "Number of the password. Raise it to send a new `password_wo`: " +
					"Terraform does not store the password, so it cannot see that it changed.",
				Validators: []validator.Int64{int64validator.AtLeast(0)},
			},
			"ip_allowlist": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				MarkdownDescription: fmt.Sprintf("IP addresses and CIDR ranges that may sign in, at most %d. ", maxIPAllowlistEntries) +
					"Without it, the login works from every address.",
				Validators: []validator.Set{
					setvalidator.SizeAtMost(maxIPAllowlistEntries),
					notOpenToAll{},
					setvalidator.ValueStringsAre(ipOrCIDR{}),
				},
			},
			"username": idAttribute("User name for the SFTP sign-in. FileFeed makes it."),
			"host":     idAttribute("SFTP host that the client connects to."),
			"port": schema.Int64Attribute{
				Computed:            true,
				MarkdownDescription: "SFTP port that the client connects to.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"created_at": createdAtAttribute(),
		},
	}
}

func (r *connectionResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.AtLeastOneOf(path.MatchRoot("ssh_public_keys"), path.MatchRoot("password_wo")),
		resourcevalidator.RequiredTogether(path.MatchRoot("password_wo"), path.MatchRoot("password_wo_version")),
	}
}

// ModifyPlan stops a plan that takes the password out. The API cannot remove a
// password, so the login would go on accepting the old one while the
// configuration says that there is none.
func (r *connectionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var before, after types.Int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("password_wo_version"), &before)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("password_wo_version"), &after)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !before.IsNull() && after.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("password_wo_version"), "The password of a login cannot be removed",
			"The login would go on accepting the old password. To end it, keep password_wo, set it to a random value that nobody has, "+
				"and raise password_wo_version. The SSH keys go on working.")
	}
}

func (r *connectionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan connectionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	password := writeOnly(ctx, req.Config, path.Root("password_wo"), &resp.Diagnostics)
	allowlist := ipAllowlistOf(ctx, plan.IPAllowlist, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.data.workspace(ctx, &resp.Diagnostics); resp.Diagnostics.HasError() {
		return
	}
	connection, err := r.data.client.CreateConnection(ctx, client.ConnectionCreate{
		Name:        plan.Name.ValueString(),
		Password:    password.ValueString(),
		PublicKeys:  strings.Join(sshKeyLines(plan.SSHPublicKeys), "\n"),
		IPAllowlist: allowlist,
	})
	if err != nil {
		addCreateError(&resp.Diagnostics, "Could not create the connection", err)
		return
	}
	plan.setComputed(connection)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

func (r *connectionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state connectionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	connection, err := r.data.client.GetConnection(ctx, state.ID.ValueString())
	if err != nil {
		if r.data.gone(ctx, req.Private, "", err, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		} else if !resp.Diagnostics.HasError() {
			addAPIError(&resp.Diagnostics, "Could not read the connection", err)
		}
		return
	}
	if !connection.IsHostedSFTP() {
		resp.Diagnostics.AddError("This connection is not a hosted SFTP login",
			fmt.Sprintf("The connection %q is an email inbox or an SFTP server of your own. filefeed_connection manages hosted SFTP logins only.", connection.Name))
		return
	}

	state.setComputed(connection)
	state.Name = types.StringValue(connection.Name)
	keys := publicKeySet(ctx, connection, &resp.Diagnostics)
	if !sameSSHKeys(state.SSHPublicKeys, keys) {
		state.SSHPublicKeys = keys
	}
	state.IPAllowlist = ipAllowlistSet(ctx, connection, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

func (r *connectionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state connectionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var body client.ConnectionUpdate
	changed := false
	if !plan.Name.Equal(state.Name) {
		body.Name = plan.Name.ValueStringPointer()
		changed = true
	}
	if !sameSSHKeys(plan.SSHPublicKeys, state.SSHPublicKeys) {
		if plan.SSHPublicKeys.IsNull() {
			body.PublicKeys = client.JSONValue(nil)
		} else {
			body.PublicKeys = client.JSONValue(strings.Join(sshKeyLines(plan.SSHPublicKeys), "\n"))
		}
		changed = true
	}
	if !plan.IPAllowlist.Equal(state.IPAllowlist) {
		if plan.IPAllowlist.IsNull() {
			body.IPAllowlist = client.JSONValue(nil)
		} else {
			body.IPAllowlist = client.JSONValue(ipAllowlistOf(ctx, plan.IPAllowlist, &resp.Diagnostics))
		}
		changed = true
	}
	if !plan.PasswordWOVersion.Equal(state.PasswordWOVersion) {
		password := writeOnly(ctx, req.Config, path.Root("password_wo"), &resp.Diagnostics)
		body.Password = password.ValueStringPointer()
		changed = true
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// The API refuses a request that changes nothing.
	if changed {
		connection, err := r.data.client.UpdateConnection(ctx, state.ID.ValueString(), body)
		if err != nil {
			addAPIError(&resp.Diagnostics, "Could not change the connection", err)
			return
		}
		plan.setComputed(connection)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *connectionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state connectionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.client.DeleteConnection(ctx, state.ID.ValueString())
	if err != nil && !r.data.gone(ctx, req.Private, "", err, &resp.Diagnostics) && !resp.Diagnostics.HasError() {
		addAPIError(&resp.Diagnostics, "Could not delete the connection", err)
	}
}

func (r *connectionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	resp.Diagnostics.AddWarning("A password of this login stays in force",
		"FileFeed does not say whether a login has a password, so the plan cannot show one. If the login was made with a password "+
			"and only its SSH keys may sign in from now on, set password_wo to a random value that nobody has, with password_wo_version = 1, and keep both in the configuration.")
}

// setComputed fills in what only the server knows.
func (m *connectionModel) setComputed(connection *client.Connection) {
	m.ID = types.StringValue(connection.ID)
	m.Username = stringOrNull(connection.Username)
	m.CreatedAt = types.StringValue(connection.CreatedAt)
	m.Host, m.Port = types.StringNull(), types.Int64Null()
	if connection.Server != nil {
		m.Host = stringOrNull(connection.Server.Host)
		m.Port = types.Int64PointerValue(connection.Server.Port)
	}
	// A write-only value is never part of the state.
	m.PasswordWO = types.StringNull()
}

func publicKeySet(ctx context.Context, connection *client.Connection, diags *diag.Diagnostics) types.Set {
	var lines []string
	if connection.PublicKeys != nil {
		for line := range strings.Lines(*connection.PublicKeys) {
			if clean := cleanSSHKey(line); clean != "" {
				lines = append(lines, clean)
			}
		}
	}
	return stringSet(ctx, lines, diags)
}

func ipAllowlistSet(ctx context.Context, connection *client.Connection, diags *diag.Diagnostics) types.Set {
	return stringSet(ctx, connection.IPAllowlist, diags)
}

// stringSet makes a set, or null when there is nothing in it.
func stringSet(ctx context.Context, items []string, diags *diag.Diagnostics) types.Set {
	if len(items) == 0 {
		return types.SetNull(types.StringType)
	}
	set, more := types.SetValueFrom(ctx, types.StringType, items)
	diags.Append(more...)
	return set
}

func ipAllowlistOf(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	var items []string
	if !set.IsNull() {
		diags.Append(set.ElementsAs(ctx, &items, false)...)
		slices.Sort(items)
	}
	return items
}

// notOpenToAll refuses an empty allow list. The API reads it as "every address",
// and who writes an empty list may well mean "no address".
type notOpenToAll struct{}

func (notOpenToAll) Description(context.Context) string               { return "at least one address" }
func (v notOpenToAll) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (notOpenToAll) ValidateSet(_ context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || len(req.ConfigValue.Elements()) > 0 {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "The allow list is empty",
		"An empty list would let every address in. Leave ip_allowlist out to allow every address. "+
			"To let nobody in, use an address that cannot connect, such as 192.0.2.1.")
}

// ipOrCIDR accepts one IP address or one CIDR range, as the API does.
type ipOrCIDR struct{}

func (ipOrCIDR) Description(context.Context) string               { return "an IP address or a CIDR range" }
func (v ipOrCIDR) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (ipOrCIDR) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	address, err := netip.ParseAddr(value)
	if err == nil && address.Zone() == "" {
		return
	}
	if _, err := netip.ParsePrefix(value); err == nil {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Not an IP address or a CIDR range",
		fmt.Sprintf("%q is neither an address such as 203.0.113.7 nor a range such as 203.0.113.0/24.", value))
}
