package provider

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

const (
	linkShare  = "share"
	linkUpload = "upload"

	maxLinkUses     = 1_000_000
	maxLinkFileSize = 5 << 30
)

var (
	_ resource.ResourceWithConfigure        = (*shareLinkResource)(nil)
	_ resource.ResourceWithConfigValidators = (*shareLinkResource)(nil)
	_ resource.ResourceWithValidateConfig   = (*shareLinkResource)(nil)
)

type shareLinkResource struct {
	data *providerData
}

type shareLinkModel struct {
	ID                types.String      `tfsdk:"id"`
	ConnectionID      types.String      `tfsdk:"connection_id"`
	Type              types.String      `tfsdk:"type"`
	Path              types.String      `tfsdk:"path"`
	Name              types.String      `tfsdk:"name"`
	PasswordWO        types.String      `tfsdk:"password_wo"`
	PasswordWOVersion types.Int64       `tfsdk:"password_wo_version"`
	ExpiresAt         timetypes.RFC3339 `tfsdk:"expires_at"`
	NeverExpires      types.Bool        `tfsdk:"never_expires"`
	MaxUses           types.Int64       `tfsdk:"max_uses"`
	MaxFileSizeBytes  types.Int64       `tfsdk:"max_file_size_bytes"`
	URL               types.String      `tfsdk:"url"`
	Status            types.String      `tfsdk:"status"`
	CreatedAt         types.String      `tfsdk:"created_at"`
}

func newShareLinkResource() resource.Resource { return &shareLinkResource{} }

func (r *shareLinkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_link"
}

func (r *shareLinkResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = dataFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *shareLinkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replaceString := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A link for a person with no SFTP login: to download a file or a folder, or to upload files into a folder.\n\n" +
			"A link cannot be changed. A change of any attribute ends the link and makes a new one with a new `url`. " +
			"A link that has expired stays in the state with the `status` `expired`.\n\n" +
			"FileFeed shows the address of a link once, when it is made. So a link that exists cannot be imported.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("Id of the link."),
			"connection_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Id of the connection that holds the files.",
				PlanModifiers:       replaceString,
			},
			"type": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`share` to download, `upload` to let a person send files.",
				PlanModifiers:       replaceString,
				Validators:          []validator.String{stringvalidator.OneOf(linkShare, linkUpload)},
			},
			"path": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(""),
				MarkdownDescription: "File or folder in the connection, with no slash at the start or the end, for example `reports/2027`. " +
					"The default is the whole folder of the connection. For `share` it must exist. For `upload` the folder is made when it is missing.",
				PlanModifiers: replaceString,
				Validators:    []validator.String{linkPath()},
			},
			"name": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Text that the person sees on the page of the link, at most 200 characters.",
				PlanModifiers:       replaceString,
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 200), noOuterSpaces()},
			},
			"password_wo": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
				MarkdownDescription: "Password of the link, 8 to 72 bytes. It is write-only: it is sent to FileFeed and never stored in the plan or in the state. " +
					"Needs Terraform 1.11 or OpenTofu 1.11, or later. Set `password_wo_version` with it.",
				Validators: []validator.String{stringvalidator.LengthBetween(8, 72)},
			},
			"password_wo_version": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Number of the password. Raise it to use a new `password_wo`. That makes a new link.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
				Validators:          []validator.Int64{int64validator.AtLeast(0)},
			},
			"expires_at": schema.StringAttribute{
				CustomType: timetypes.RFC3339Type{},
				Optional:   true,
				Computed:   true,
				MarkdownDescription: "When the link ends, as an RFC 3339 time at most 365 days ahead, for example `2027-06-30T00:00:00Z`. " +
					"Without it, the link ends 30 days after it was made.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"never_expires": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Set it to `true` for a link with no end. It cannot be used with `expires_at`.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"max_uses": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "How many downloads or uploads the link allows. Without it there is no limit.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
				Validators:          []validator.Int64{int64validator.Between(1, maxLinkUses)},
			},
			"max_file_size_bytes": schema.Int64Attribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Largest file that an `upload` link takes, in bytes. The default is 1 GiB and the most is 5 GiB.",
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
					int64planmodifier.RequiresReplaceIfConfigured(),
				},
				Validators: []validator.Int64{int64validator.Between(1, maxLinkFileSize)},
			},
			"url": schema.StringAttribute{
				Computed:            true,
				Sensitive:           true,
				MarkdownDescription: "Address of the link. Who has it can use the link, so it is marked as sensitive. It is stored in the state.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"status":     idAttribute("State of the link: `active`, `expired`, `exhausted` or `locked`."),
			"created_at": createdAtAttribute(),
		},
	}
}

func (r *shareLinkResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.RequiredTogether(path.MatchRoot("password_wo"), path.MatchRoot("password_wo_version")),
	}
}

func (r *shareLinkResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config shareLinkModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.NeverExpires.ValueBool() && !config.ExpiresAt.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("never_expires"), "The link has an end and no end",
			"Set expires_at or never_expires = true, not both.")
	}
	if config.Type.ValueString() == linkShare && !config.MaxFileSizeBytes.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("max_file_size_bytes"), "Only an upload link has a largest file",
			"Leave max_file_size_bytes out for a link of the type share.")
	}
}

func (r *shareLinkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan shareLinkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	password := writeOnly(ctx, req.Config, path.Root("password_wo"), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	body := client.ShareLinkCreate{
		ConnectionID: plan.ConnectionID.ValueString(),
		Type:         strings.ToUpper(plan.Type.ValueString()),
		Path:         plan.Path.ValueString(),
		Name:         plan.Name.ValueStringPointer(),
		Password:     password.ValueStringPointer(),
		MaxUses:      plan.MaxUses.ValueInt64Pointer(),
	}
	if !plan.MaxFileSizeBytes.IsUnknown() {
		body.MaxFileSizeBytes = plan.MaxFileSizeBytes.ValueInt64Pointer()
	}
	switch {
	case plan.NeverExpires.ValueBool():
		body.ExpiresAt = client.JSONValue(nil)
	case !plan.ExpiresAt.IsNull() && !plan.ExpiresAt.IsUnknown():
		body.ExpiresAt = client.JSONValue(plan.ExpiresAt.ValueString())
	}

	link, err := r.data.client.CreateShareLink(ctx, body)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Could not create the link", err)
		return
	}
	plan.ID = types.StringValue(link.ID)
	plan.URL = types.StringPointerValue(link.URL)
	plan.setComputed(link)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *shareLinkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state shareLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	link, err := r.data.client.GetShareLink(ctx, state.ID.ValueString())
	if err != nil {
		if gone(ctx, r.data.client, client.FeatureShareLinks, err, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		} else if !resp.Diagnostics.HasError() {
			addAPIError(&resp.Diagnostics, "Could not read the link", err)
		}
		return
	}
	// The API keeps a link that was ended, and nothing can bring it back.
	if link.Status == client.LinkStatusRevoked {
		resp.State.RemoveResource(ctx)
		return
	}
	state.setComputed(link)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called: each attribute that a person sets makes a new link.
// One case comes here: an attribute with a default of the server was taken out
// of the configuration, and its value stays as it is.
func (r *shareLinkResource) Update(_ context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.State.Raw = req.Plan.Raw
}

func (r *shareLinkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state shareLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.client.RevokeShareLink(ctx, state.ID.ValueString())
	if err != nil && !gone(ctx, r.data.client, client.FeatureShareLinks, err, &resp.Diagnostics) && !resp.Diagnostics.HasError() {
		addAPIError(&resp.Diagnostics, "Could not end the link", err)
	}
}

// setComputed fills in what the server decides or changes. Everything else of a
// link is fixed when it is made.
func (m *shareLinkModel) setComputed(link *client.ShareLink) {
	m.Status = types.StringValue(link.Status)
	m.CreatedAt = types.StringValue(link.CreatedAt)
	m.MaxFileSizeBytes = types.Int64PointerValue(link.MaxFileSizeBytes)
	m.PasswordWO = types.StringNull()

	// The API answers in UTC with milliseconds. Keep the form of the
	// configuration when it is the same moment.
	if link.ExpiresAt == nil {
		m.ExpiresAt = timetypes.NewRFC3339Null()
		return
	}
	if current, err := time.Parse(time.RFC3339, m.ExpiresAt.ValueString()); err == nil {
		if answered, err := time.Parse(time.RFC3339, *link.ExpiresAt); err == nil && answered.Equal(current.Truncate(time.Millisecond)) {
			return
		}
	}
	if value, diags := timetypes.NewRFC3339Value(*link.ExpiresAt); !diags.HasError() {
		m.ExpiresAt = value
	}
}

func linkPath() validator.String {
	return stringvalidator.RegexMatches(
		regexp.MustCompile(`^$|^[^/\\]+(/[^/\\]+)*$`),
		"must be a path such as reports/2027, with no slash at the start or the end and no backslash",
	)
}

func noOuterSpaces() validator.String {
	return stringvalidator.RegexMatches(regexp.MustCompile(`^\S(?s:.*\S)?$`), "must not start or end with a space")
}
