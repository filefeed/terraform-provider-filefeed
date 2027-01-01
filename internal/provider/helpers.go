package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

// addAPIError turns an error of the client into a diagnostic.
func addAPIError(diags *diag.Diagnostics, summary string, err error) {
	detail := sentence(err.Error())
	var apiErr *client.Error
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Status == http.StatusUnauthorized:
			detail += "\n\nThe API key was not accepted. Check api_key or the environment variable " + envAPIKey + "."
		case apiErr.Status == http.StatusForbidden:
			detail += "\n\nThe user of this API key may not do this. Use the key of a workspace admin."
		case apiErr.Code == "PLAN_LIMIT_REACHED":
			detail += "\n\nThe plan of the workspace is full. The data source filefeed_account shows the limits."
		}
	}
	diags.AddError(summary, detail)
}

// addCreateError is addAPIError for a request that creates something. When the
// answer was lost, the thing may be there, and Terraform does not know it.
func addCreateError(diags *diag.Diagnostics, summary string, err error) {
	if client.MayHaveWorked(err) {
		diags.AddError(summary, sentence(err.Error())+"\n\nFileFeed may have made it all the same, and Terraform does not know it. "+
			"Look in the dashboard before you run this again. If it is there, import it or delete it.")
		return
	}
	addAPIError(diags, summary, err)
}

// workspaceKey is the place in the private state of a resource that holds the id
// of its workspace. Private state is not shown to anybody.
const workspaceKey = "workspace"

type privateState interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// workspace gives the id of the workspace of the API key. A create asks for it
// first, so a wrong address or key stops it before anything is made.
func (d *providerData) workspace(ctx context.Context, diags *diag.Diagnostics) string {
	account, err := d.client.Owner(ctx)
	if err != nil {
		addAPIError(diags, "Could not read the workspace of the API key", err)
		return ""
	}
	return account.Workspace.ID
}

// remember notes the workspace of a resource that was just made or read.
func (d *providerData) remember(ctx context.Context, private privateState, diags *diag.Diagnostics) {
	known, more := private.GetKey(ctx, workspaceKey)
	diags.Append(more...)
	id := d.workspace(ctx, diags)
	if diags.HasError() || known != nil {
		return
	}
	value, err := json.Marshal(id)
	if err != nil {
		diags.AddError("Could not note the workspace", err.Error())
		return
	}
	diags.Append(private.SetKey(ctx, workspaceKey, value)...)
}

// gone answers whether a resource does not exist any more. An answer of 404 is
// not enough to say so, and a resource that is dropped from the state while it
// exists is a login that goes on working with nobody to look after it. The API
// also answers 404
//
//   - when base_url leads to another place,
//   - when the API key belongs to another workspace,
//   - when the user of the key may see only some connections,
//   - when a feature is off for the workspace (feature is "" for a part that
//     cannot be off).
//
// In each of these cases gone adds an error and answers false.
func (d *providerData) gone(ctx context.Context, private privateState, feature client.Feature, err error, diags *diag.Diagnostics) bool {
	if !client.IsNotFound(err) {
		return false
	}
	account, accountErr := d.client.Owner(ctx)
	if accountErr != nil {
		addAPIError(diags, "Could not check whether the resource is gone", accountErr)
		return false
	}
	if !account.SeesEverything() {
		diags.AddError("The user of this API key sees only some connections",
			"FileFeed answers 404 for what this user may not see, so the provider cannot tell whether the resource still exists. "+
				"Use the API key of a workspace admin.")
		return false
	}
	raw, more := private.GetKey(ctx, workspaceKey)
	diags.Append(more...)
	var workspace string
	if raw != nil && json.Unmarshal(raw, &workspace) == nil && workspace != account.Workspace.ID {
		diags.AddError("This API key belongs to another workspace",
			fmt.Sprintf("The resource was made in the workspace %s, and the API key is of the workspace %s (%s). "+
				"Use a key of the first one. To leave the resource as it is and forget it, take it out of the state with a removed block. OpenTofu needs -refresh=false for that.",
				workspace, account.Workspace.ID, account.Workspace.Name))
		return false
	}
	if feature == "" {
		return true
	}
	enabled, checkErr := d.client.FeatureEnabled(ctx, feature)
	if checkErr != nil {
		addAPIError(diags, "Could not check whether the feature is on", checkErr)
		return false
	}
	if !enabled {
		diags.AddError("This feature is off for the workspace",
			"The API answers 404 for every route of "+string(feature)+" in this workspace, so the provider cannot tell "+
				"whether the resource still exists. Write to support@filefeed.io to have the feature switched on.")
		return false
	}
	return true
}

// sentence starts a text with a capital and ends it with a full stop.
func sentence(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 {
		return ""
	}
	runes[0] = unicode.ToUpper(runes[0])
	if !strings.ContainsRune(".!?", runes[len(runes)-1]) {
		runes = append(runes, '.')
	}
	return string(runes)
}

// stringOrNull reads an optional text of the API. The API can store an empty
// text where the configuration has nothing.
func stringOrNull(value *string) types.String {
	if value == nil || *value == "" {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

// keepIf keeps the text that is in the state when it means the same as the one
// that the API returned, so that a form the server cleans up is not a change.
func keepIf(state types.String, fromAPI types.String, same func(a, b string) bool) types.String {
	if !state.IsNull() && !state.IsUnknown() && !fromAPI.IsNull() && same(state.ValueString(), fromAPI.ValueString()) {
		return state
	}
	return fromAPI
}

// noOuterSpaces refuses a text that the API would trim. JavaScript trims more
// than a space: also a no-break space and a byte order mark.
type noOuterSpaces struct{}

func (noOuterSpaces) Description(context.Context) string { return "must not start or end with a space" }

func (v noOuterSpaces) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (noOuterSpaces) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	value := req.ConfigValue.ValueString()
	trimmed := strings.TrimFunc(value, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
	if trimmed != value {
		resp.Diagnostics.AddAttributeError(req.Path, "A space at the start or the end",
			fmt.Sprintf("FileFeed takes the spaces around %q away. Write it without them.", value))
	}
}

func idAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Computed:            true,
		MarkdownDescription: description,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func createdAtAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Computed:            true,
		MarkdownDescription: "When it was created, as an RFC 3339 time.",
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}
