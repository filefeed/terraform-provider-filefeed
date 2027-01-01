package provider

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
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

// gone answers whether a resource does not exist any more. A 404 is not enough
// for the parts of the API that can be off: while one is off, every route of it
// answers 404. To drop the resource from the state then would leave it behind,
// running again on the day the feature comes back.
func gone(ctx context.Context, api *client.Client, feature client.Feature, err error, diags *diag.Diagnostics) bool {
	if !client.IsNotFound(err) {
		return false
	}
	enabled, checkErr := api.FeatureEnabled(ctx, feature)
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
