package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// writeOnly reads a write-only value. Only the configuration holds it: in the
// plan and in the state it is always null.
func writeOnly(ctx context.Context, config tfsdk.Config, at path.Path, diags *diag.Diagnostics) types.String {
	var value types.String
	diags.Append(config.GetAttribute(ctx, at, &value)...)
	return value
}
