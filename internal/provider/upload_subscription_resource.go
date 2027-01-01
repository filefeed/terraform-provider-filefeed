package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*uploadSubscriptionResource)(nil)
	_ resource.ResourceWithImportState = (*uploadSubscriptionResource)(nil)
)

type uploadSubscriptionResource struct {
	data *providerData
}

type uploadSubscriptionModel struct {
	ID           types.String `tfsdk:"id"`
	WebhookID    types.String `tfsdk:"webhook_id"`
	ConnectionID types.String `tfsdk:"connection_id"`
	CreatedAt    types.String `tfsdk:"created_at"`
}

func newUploadSubscriptionResource() resource.Resource { return &uploadSubscriptionResource{} }

func (r *uploadSubscriptionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_upload_subscription"
}

func (r *uploadSubscriptionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = dataFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *uploadSubscriptionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Calls a webhook when a file arrives in a connection (the event `FILE_UPLOADED`). " +
			"Files in the folder of a pipeline are not part of it: a pipeline calls its own webhooks.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("Id of the subscription."),
			"webhook_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Id of the webhook to call. A change makes a new subscription.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"connection_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Id of the connection to watch. Without it, the webhook hears of every connection of the workspace. " +
					"A change makes a new subscription.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"created_at": createdAtAttribute(),
		},
	}
}

func (r *uploadSubscriptionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan uploadSubscriptionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.data.workspace(ctx, &resp.Diagnostics); resp.Diagnostics.HasError() {
		return
	}
	subscription, err := r.data.client.CreateUploadSubscription(ctx, plan.WebhookID.ValueString(), plan.ConnectionID.ValueStringPointer())
	if err != nil {
		addCreateError(&resp.Diagnostics, "Could not subscribe the webhook to uploads", err)
		return
	}
	plan.ID = types.StringValue(subscription.ID)
	plan.CreatedAt = types.StringValue(subscription.CreatedAt)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

func (r *uploadSubscriptionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state uploadSubscriptionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	subscription, err := r.data.client.GetUploadSubscription(ctx, state.ID.ValueString())
	if err != nil {
		if r.data.gone(ctx, req.Private, client.FeatureUploadEvents, err, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		} else if !resp.Diagnostics.HasError() {
			addAPIError(&resp.Diagnostics, "Could not read the upload subscription", err)
		}
		return
	}
	state.WebhookID = types.StringValue(subscription.WebhookID)
	state.ConnectionID = types.StringPointerValue(subscription.ConnectionID)
	state.CreatedAt = types.StringValue(subscription.CreatedAt)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

// Update is never called: each attribute that a person sets makes a new one.
func (r *uploadSubscriptionResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("An upload subscription cannot be changed", "This is a bug in the provider, please report it.")
}

func (r *uploadSubscriptionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state uploadSubscriptionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.client.DeleteUploadSubscription(ctx, state.ID.ValueString())
	if err != nil && !r.data.gone(ctx, req.Private, client.FeatureUploadEvents, err, &resp.Diagnostics) && !resp.Diagnostics.HasError() {
		addAPIError(&resp.Diagnostics, "Could not delete the upload subscription", err)
	}
}

func (r *uploadSubscriptionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
