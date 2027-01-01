package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*webhookResource)(nil)
	_ resource.ResourceWithImportState = (*webhookResource)(nil)
)

type webhookResource struct {
	data *providerData
}

type webhookModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Description   types.String `tfsdk:"description"`
	URL           types.String `tfsdk:"url"`
	Headers       types.Map    `tfsdk:"headers"`
	Enabled       types.Bool   `tfsdk:"enabled"`
	SigningSecret types.String `tfsdk:"signing_secret"`
	CreatedAt     types.String `tfsdk:"created_at"`
}

func newWebhookResource() resource.Resource { return &webhookResource{} }

func (r *webhookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhook"
}

func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = dataFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *webhookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An endpoint of yours that FileFeed calls. A webhook gets no call by itself: " +
			"add a `filefeed_upload_subscription` to hear of uploads, or choose the webhook in a pipeline.\n\n" +
			"FileFeed signs each call with `signing_secret`. Check the signature before you trust a call: " +
			"[how to verify it](https://docs.filefeed.io/automated-flows/file-arrival-webhook).",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("Id of the webhook."),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Name of the webhook, 3 to 100 characters. No other webhook of the workspace may have it.",
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(3, 100)},
			},
			"description": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "A note for your team, at most 500 characters.",
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 500)},
			},
			"url": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Address that FileFeed calls. It must be reachable from the internet.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(regexp.MustCompile(`^https?://[^/\s]+`), "must start with https:// or http://"),
				},
			},
			"headers": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Sensitive:   true,
				MarkdownDescription: "Extra HTTP headers of each call, for example a key for your endpoint. They are stored in the state. " +
					"FileFeed does not send " + codeList(blockedHeaders) + ".",
				Validators: []validator.Map{mapvalidator.SizeAtLeast(1), mapvalidator.KeysAre(headerName{})},
			},
			"enabled": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
				MarkdownDescription: "Whether FileFeed calls the webhook. The default is `true`.",
			},
			"signing_secret": schema.StringAttribute{
				Computed:            true,
				Sensitive:           true,
				MarkdownDescription: "Secret of the signature (HMAC SHA-256). FileFeed makes it. It is stored in the state.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": createdAtAttribute(),
		},
	}
}

func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	body := plan.body(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.data.workspace(ctx, &resp.Diagnostics); resp.Diagnostics.HasError() {
		return
	}
	webhook, err := r.data.client.CreateWebhook(ctx, body)
	if err != nil {
		addCreateError(&resp.Diagnostics, "Could not create the webhook", err)
		return
	}
	plan.ID = types.StringValue(webhook.ID)
	plan.CreatedAt = types.StringValue(webhook.CreatedAt)
	plan.SigningSecret = types.StringValue(webhook.Secret)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

func (r *webhookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	webhook, err := r.data.client.GetWebhook(ctx, state.ID.ValueString())
	if err != nil {
		if r.data.gone(ctx, req.Private, "", err, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		} else if !resp.Diagnostics.HasError() {
			addAPIError(&resp.Diagnostics, "Could not read the webhook", err)
		}
		return
	}
	// The secret is not in this answer. It does not change, so it is asked for
	// only when the state has none, which is after an import.
	if state.SigningSecret.IsNull() {
		secret, err := r.data.client.GetWebhookSecret(ctx, webhook.ID)
		if err != nil {
			addAPIError(&resp.Diagnostics, "Could not read the signing secret of the webhook", err)
			return
		}
		state.SigningSecret = types.StringValue(secret)
	}

	state.ID = types.StringValue(webhook.ID)
	state.Name = types.StringValue(webhook.Name)
	state.Description = stringOrNull(webhook.Description)
	state.URL = types.StringValue(webhook.URL)
	state.Enabled = types.BoolValue(webhook.IsActive)
	state.CreatedAt = types.StringValue(webhook.CreatedAt)
	state.Headers = types.MapNull(types.StringType)
	if len(webhook.Headers) > 0 {
		headers, more := types.MapValueFrom(ctx, types.StringType, webhook.Headers)
		resp.Diagnostics.Append(more...)
		state.Headers = headers
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	r.data.remember(ctx, resp.Private, &resp.Diagnostics)
}

func (r *webhookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	body := plan.body(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.data.client.UpdateWebhook(ctx, plan.ID.ValueString(), body); err != nil {
		addAPIError(&resp.Diagnostics, "Could not change the webhook", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *webhookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.client.DeleteWebhook(ctx, state.ID.ValueString())
	if err != nil && !r.data.gone(ctx, req.Private, "", err, &resp.Diagnostics) && !resp.Diagnostics.HasError() {
		addAPIError(&resp.Diagnostics, "Could not delete the webhook", err)
	}
}

func (r *webhookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (m *webhookModel) body(ctx context.Context, diags *diag.Diagnostics) client.WebhookBody {
	headers := map[string]string{}
	if !m.Headers.IsNull() {
		diags.Append(m.Headers.ElementsAs(ctx, &headers, false)...)
	}
	return client.WebhookBody{
		Name:        m.Name.ValueString(),
		Description: m.Description.ValueString(),
		URL:         m.URL.ValueString(),
		Headers:     headers,
		IsActive:    m.Enabled.ValueBool(),
	}
}

// blockedHeaders are dropped by the API without a word. A header that never
// arrives is hard to find, so the provider refuses it.
var blockedHeaders = []string{
	"Authorization", "Connection", "Cookie", "Host", "Proxy-Authorization", "Set-Cookie", "Transfer-Encoding",
	"Upgrade", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip",
}

var headerNamePattern = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

type headerName struct{}

func (headerName) Description(context.Context) string {
	return "an HTTP header name that FileFeed sends"
}
func (v headerName) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (headerName) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	name := req.ConfigValue.ValueString()
	if !headerNamePattern.MatchString(name) {
		resp.Diagnostics.AddAttributeError(req.Path, "Not an HTTP header name", fmt.Sprintf("%q is not the name of an HTTP header.", name))
		return
	}
	if slices.ContainsFunc(blockedHeaders, func(blocked string) bool { return strings.EqualFold(blocked, name) }) {
		resp.Diagnostics.AddAttributeError(req.Path, "FileFeed does not send this header",
			fmt.Sprintf("FileFeed drops the header %s. Use a name of your own for a key, for example X-Api-Key.", name))
	}
}

func codeList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = "`" + item + "`"
	}
	return strings.Join(quoted[:len(quoted)-1], ", ") + " or " + quoted[len(quoted)-1]
}
