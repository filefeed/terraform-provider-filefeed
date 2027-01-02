package provider

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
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

	// defaultLinkLife is how long the API lets a new link live when nobody says when it ends.
	defaultLinkLife = 30 * 24 * time.Hour
)

var (
	_ resource.ResourceWithConfigure        = (*shareLinkResource)(nil)
	_ resource.ResourceWithConfigValidators = (*shareLinkResource)(nil)
	_ resource.ResourceWithModifyPlan       = (*shareLinkResource)(nil)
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
	EndsAt            types.String      `tfsdk:"ends_at"`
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
			"The end, the use limit and the password of a link can change, and its `url` stays the same. " +
			"A change of any other attribute ends the link and makes a new one with a new `url`.\n\n" +
			"A link that has expired stays in the state with the `status` `expired`. A later `expires_at` opens it again. " +
			"For a new `url` with nothing else changed, run `terraform apply -replace=filefeed_share_link.NAME`.\n\n" +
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
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 200), noOuterSpaces{}},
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
				Optional: true,
				MarkdownDescription: "Number of the password. Raise it to use a new `password_wo`, which also opens a link that is `locked`. " +
					"When you take both out, the link has no password any more. A password that was set in the dashboard does not show here.",
				Validators: []validator.Int64{int64validator.AtLeast(0)},
			},
			"expires_at": schema.StringAttribute{
				CustomType: timetypes.RFC3339Type{},
				Optional:   true,
				MarkdownDescription: "When the link ends, as an RFC 3339 time at most 365 days ahead, for example `2027-06-30T00:00:00Z`. " +
					"Without it, a new link ends after 30 days. When you take it out, the link ends 30 days after that change.",
			},
			"never_expires": schema.BoolAttribute{
				Optional: true,
				MarkdownDescription: "Set it to `true` for a link with no end. It cannot be used with `expires_at`. " +
					"When you take it out, the link ends 30 days after that change.",
			},
			"max_uses": schema.Int64Attribute{
				Optional: true,
				MarkdownDescription: "How many downloads or uploads the link allows, counted from when it was made. " +
					"It cannot be lower than the uses so far. Without it there is no limit.",
				Validators: []validator.Int64{int64validator.Between(1, maxLinkUses)},
			},
			"max_file_size_bytes": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Largest file that an `upload` link takes, in bytes. The default is 1 GiB and the most is 5 GiB.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
				Validators:          []validator.Int64{int64validator.Between(1, maxLinkFileSize)},
			},
			"ends_at": idAttribute("When the link ends. It is null for a link with no end."),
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
	if config.NeverExpires.ValueBool() && !config.ExpiresAt.IsNull() && !config.ExpiresAt.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("never_expires"), "The link has an end and no end",
			"Set expires_at or never_expires = true, not both.")
	}
	if config.Type.ValueString() == linkShare && !config.MaxFileSizeBytes.IsNull() && !config.MaxFileSizeBytes.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("max_file_size_bytes"), "Only an upload link has a largest file",
			"Leave max_file_size_bytes out for a link of the type share.")
	}
}

// ModifyPlan says which computed values a change in place can move. Without it
// the plan promises the old ones, and Terraform refuses the new ones.
func (r *shareLinkResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var state, plan shareLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// ignore_changes can keep never_expires = true of the state next to a new end,
	// and that end would never be set. ValidateConfig does not see it, and the
	// configuration here holds the ignored values too, so only the state tells which
	// of the two is new. A new never_expires = true next to an old end is no problem.
	oldNever := state.NeverExpires.ValueBool() && state.ExpiresAt.IsNull()
	if oldNever && plan.NeverExpires.ValueBool() && !plan.ExpiresAt.IsNull() && !plan.ExpiresAt.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("never_expires"), "The link has an end and no end",
			"The state has never_expires = true, and ignore_changes keeps it there next to the expires_at of the configuration. "+
				"Take never_expires out of ignore_changes.")
		return
	}
	movesEnd := plan.movesEnd(&state)
	if movesEnd {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("ends_at"), types.StringUnknown())...)
	}
	if movesEnd || !plan.MaxUses.Equal(state.MaxUses) || !plan.PasswordWOVersion.Equal(state.PasswordWOVersion) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), types.StringUnknown())...)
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
		ConnectionID:     plan.ConnectionID.ValueString(),
		Type:             strings.ToUpper(plan.Type.ValueString()),
		Path:             plan.Path.ValueString(),
		Name:             plan.Name.ValueStringPointer(),
		Password:         password.ValueStringPointer(),
		MaxUses:          plan.MaxUses.ValueInt64Pointer(),
		ExpiresAt:        plan.writtenEnd(),
		MaxFileSizeBytes: plan.MaxFileSizeBytes.ValueInt64Pointer(),
	}

	if r.data.workspace(ctx, &resp.Diagnostics); resp.Diagnostics.HasError() {
		return
	}
	link, err := r.data.client.CreateShareLink(ctx, body)
	if err != nil {
		addCreateError(&resp.Diagnostics, "Could not create the link", err)
		return
	}
	plan.ID = types.StringValue(link.ID)
	plan.URL = types.StringPointerValue(link.URL)
	plan.setComputed(link)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

func (r *shareLinkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state shareLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	link, err := r.data.client.GetShareLink(ctx, state.ID.ValueString())
	if err != nil {
		if r.data.gone(ctx, req.Private, client.FeatureShareLinks, err, &resp.Diagnostics) {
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
	state.MaxUses = types.Int64PointerValue(link.MaxUses)
	state.readEnd(link, &resp.Diagnostics)
	// The link is open to everybody who has the address. Without its number the
	// password is in the next plan again.
	if !link.HasPassword {
		state.PasswordWOVersion = types.Int64Null()
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

// Update sends only what changed: the API refuses a request with nothing in it,
// and an end that has passed, also when it is the one the link has.
func (r *shareLinkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state shareLinkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	password := writeOnly(ctx, req.Config, path.Root("password_wo"), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	var body client.ShareLinkUpdate
	if plan.movesEnd(&state) {
		if body.ExpiresAt = plan.writtenEnd(); body.ExpiresAt == nil {
			body.ExpiresAt = client.JSONValue(time.Now().UTC().Add(defaultLinkLife).Format(time.RFC3339))
		}
	}
	if !plan.MaxUses.Equal(state.MaxUses) {
		body.MaxUses = client.JSONValue(plan.MaxUses.ValueInt64Pointer())
	}
	if !plan.PasswordWOVersion.Equal(state.PasswordWOVersion) {
		// Only a configuration with no password takes the password away. An empty
		// text in place of a missing one makes the API refuse the change.
		if plan.PasswordWOVersion.IsNull() {
			body.Password = client.JSONValue(nil)
		} else {
			body.Password = client.JSONValue(password.ValueString())
		}
	}

	// What the plan already names must stay as it is, or Terraform refuses it. The
	// next read brings what another person changed since the plan.
	status, endsAt := state.Status, state.EndsAt
	if body != (client.ShareLinkUpdate{}) {
		link, err := r.data.client.UpdateShareLink(ctx, state.ID.ValueString(), body)
		if err != nil {
			addAPIError(&resp.Diagnostics, "Could not change the link", err)
			return
		}
		status, endsAt = types.StringValue(link.Status), types.StringPointerValue(link.ExpiresAt)
	}
	if plan.Status.IsUnknown() {
		plan.Status = status
	}
	if plan.EndsAt.IsUnknown() {
		plan.EndsAt = endsAt
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *shareLinkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state shareLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.client.RevokeShareLink(ctx, state.ID.ValueString())
	if err != nil && !r.data.gone(ctx, req.Private, client.FeatureShareLinks, err, &resp.Diagnostics) && !resp.Diagnostics.HasError() {
		addAPIError(&resp.Diagnostics, "Could not end the link", err)
	}
}

// writtenEnd is the end that the configuration names, as the API takes it: a
// time, or null for no end. It is nil when the configuration names none.
func (m *shareLinkModel) writtenEnd() *json.RawMessage {
	switch {
	case m.NeverExpires.ValueBool():
		return client.JSONValue(nil)
	case !m.ExpiresAt.IsNull():
		return client.JSONValue(m.ExpiresAt.ValueString())
	}
	return nil
}

// movesEnd says whether the plan m gives the link another end than it has in the
// state. A value that is not known yet can turn out to be another end.
func (m *shareLinkModel) movesEnd(state *shareLinkModel) bool {
	switch {
	case m.NeverExpires.IsUnknown() || m.ExpiresAt.IsUnknown():
		return true
	case m.NeverExpires.ValueBool():
		return !state.EndsAt.IsNull()
	case !m.ExpiresAt.IsNull():
		return !sameTime(m.ExpiresAt.ValueString(), state.EndsAt.ValueString())
	case state.NeverExpires.ValueBool() || !state.ExpiresAt.IsNull():
		return true // the end was taken out of the configuration
	}
	// To write never_expires = false asks for an end, whichever it is.
	return !m.NeverExpires.IsNull() && state.EndsAt.IsNull()
}

// readEnd takes the end of the link over into the state, so that a change in the
// dashboard shows in the plan. When the configuration says nothing about the end,
// it is not for Terraform to keep, and only ends_at shows it.
//
// Each attribute shows a change only where the configuration has a value. To
// move the end from one to the other would break ignore_changes on one of them.
func (m *shareLinkModel) readEnd(link *client.ShareLink, diags *diag.Diagnostics) {
	if !m.NeverExpires.IsNull() {
		m.NeverExpires = types.BoolValue(link.ExpiresAt == nil)
	}
	switch {
	case m.ExpiresAt.IsNull():
	case link.ExpiresAt == nil:
		m.ExpiresAt = timetypes.NewRFC3339Null()
	case !sameTime(m.ExpiresAt.ValueString(), *link.ExpiresAt):
		end, more := timetypes.NewRFC3339Value(*link.ExpiresAt)
		diags.Append(more...)
		m.ExpiresAt = end
	}
}

// sameTime compares two RFC 3339 times as the API stores them: the zone does not
// matter, and nothing below a millisecond does.
func sameTime(a, b string) bool {
	first, errA := time.Parse(time.RFC3339, a)
	second, errB := time.Parse(time.RFC3339, b)
	return errA == nil && errB == nil && first.UnixMilli() == second.UnixMilli()
}

// setComputed fills in what the server decides.
func (m *shareLinkModel) setComputed(link *client.ShareLink) {
	m.Status = types.StringValue(link.Status)
	m.CreatedAt = types.StringValue(link.CreatedAt)
	m.EndsAt = types.StringPointerValue(link.ExpiresAt)
	m.PasswordWO = types.StringNull()
}

func linkPath() validator.String {
	return stringvalidator.RegexMatches(
		regexp.MustCompile(`^$|^[^/\\]+(/[^/\\]+)*$`),
		"must be a path such as reports/2027, with no slash at the start or the end and no backslash",
	)
}
