package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"golang.org/x/crypto/ssh"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

// login is a connection for the tests of what hangs on one.
func login(t *testing.T, name string) string {
	t.Helper()
	return fmt.Sprintf("resource \"filefeed_connection\" \"test\" {\n  name            = %q\n  ssh_public_keys = [%q]\n}\n", name, newKey(t, "").public)
}

func action(name string, want plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, want)}}
}

func TestAccWebhook(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	const name = "filefeed_webhook.test"
	hook, connection := accName("hook"), accName("hooked")
	base := login(t, connection)
	var secret, subscription string

	config := func(webhook, subscription string) string {
		return b.config(base + fmt.Sprintf("resource \"filefeed_webhook\" \"test\" {\n  name = %q\n%s}\n", hook, webhook) + subscription)
	}
	const all = "resource \"filefeed_upload_subscription\" \"test\" {\n  webhook_id = filefeed_webhook.test.id\n}\n"
	const one = "resource \"filefeed_upload_subscription\" \"test\" {\n  webhook_id = filefeed_webhook.test.id\n  connection_id = filefeed_connection.test.id\n}\n"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			{
				Config: config("  url = \"https://example.com/a\"\n  headers = { X-Key = \"one\" }\n  description = \"first\"\n", one),
				Check: resource.ComposeAggregateTestCheckFunc(
					attribute(name, "signing_secret", &secret),
					attribute("filefeed_upload_subscription.test", "id", &subscription),
					resource.TestCheckResourceAttr(name, "enabled", "true"),
					resource.TestCheckResourceAttrPair("filefeed_upload_subscription.test", "connection_id", "filefeed_connection.test", "id"),
				),
			},
			{ResourceName: name, ImportState: true, ImportStateKind: resource.ImportBlockWithID},
			{ResourceName: "filefeed_upload_subscription.test", ImportState: true, ImportStateKind: resource.ImportBlockWithID},
			{
				// A new address with the same headers: the API wants the headers again.
				Config:           config("  url = \"https://example.com/b\"\n  headers = { X-Key = \"one\" }\n  enabled = false\n", one),
				ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "url", "https://example.com/b"),
					resource.TestCheckResourceAttr(name, "enabled", "false"),
					resource.TestCheckNoResourceAttr(name, "description"),
					resource.TestCheckResourceAttrPtr(name, "signing_secret", &secret),
					resource.TestCheckResourceAttrPtr("filefeed_upload_subscription.test", "id", &subscription),
				),
			},
			{
				// The headers go, and the webhook hears of every connection.
				Config:           config("  url = \"https://example.com/b\"\n", all),
				ConfigPlanChecks: action("filefeed_upload_subscription.test", plancheck.ResourceActionDestroyBeforeCreate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(name, "headers"),
					resource.TestCheckNoResourceAttr("filefeed_upload_subscription.test", "connection_id"),
				),
			},
		},
	})
}

func TestAccWebhook_validation(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	cases := map[string]struct{ body, want string }{
		"short name":     {`name = "ab", url = "https://example.com"`, "must be between 3 and 100"},
		"no scheme":      {`name = "abc", url = "example.com"`, "must start with https"},
		"blocked header": {`name = "abc", url = "https://example.com", headers = { authorization = "x" }`, "does not send this header"},
		"bad header":     {`name = "abc", url = "https://example.com", headers = { "a b" = "x" }`, "Not an HTTP header name"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(),
				Steps: []resource.TestStep{{
					Config:      b.config("resource \"filefeed_webhook\" \"test\" {\n  " + strings.ReplaceAll(test.body, ", ", "\n  ") + "\n}\n"),
					PlanOnly:    true,
					ExpectError: match(strings.ReplaceAll(test.want, " ", `\s+`)),
				}},
			})
		})
	}
}

func TestAccShareLink(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("links")
	base := login(t, connection)
	in60Days := time.Now().Add(60 * 24 * time.Hour).In(time.FixedZone("", 2*60*60)).Format(time.RFC3339)
	var id, url, end string

	config := func(upload string) string {
		return b.config(base + fmt.Sprintf(`
resource "filefeed_share_link" "upload" {
  connection_id = filefeed_connection.test.id
  type          = "upload"
  path          = "inbox/2027"
%s}
resource "filefeed_share_link" "share" {
  connection_id = filefeed_connection.test.id
  type          = "share"
  never_expires = true
}
`, upload))
	}
	const upload, share = "filefeed_share_link.upload", "filefeed_share_link.share"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					attribute(upload, "id", &id),
					attribute(upload, "url", &url),
					resource.TestCheckResourceAttr(upload, "status", "active"),
					resource.TestCheckResourceAttrSet(upload, "ends_at"),
					resource.TestCheckNoResourceAttr(share, "ends_at"),
					resource.TestCheckResourceAttr(share, "path", ""),
				),
			},
			{
				// The time has another zone than the answer of the API, and it is no change after the apply.
				Config:           config(fmt.Sprintf("  expires_at = %q\n  max_uses = 3\n  max_file_size_bytes = 1000\n  name = \"Send us files\"\n", in60Days)),
				ConfigPlanChecks: action(upload, plancheck.ResourceActionDestroyBeforeCreate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(upload, "expires_at", in60Days),
					resource.TestCheckResourceAttr(upload, "max_file_size_bytes", "1000"),
					attribute(upload, "id", &id),
				),
			},
			{
				// The link is ended by another person. It cannot come back, so a new one is made.
				PreConfig: func() {
					if err := b.api.RevokeShareLink(t.Context(), id); err != nil {
						t.Fatal(err)
					}
				},
				Config:           config(fmt.Sprintf("  expires_at = %q\n  max_uses = 3\n  max_file_size_bytes = 1000\n  name = \"Send us files\"\n", in60Days)),
				ConfigPlanChecks: action(upload, plancheck.ResourceActionCreate),
			},
			{
				// To write out what is so already sends nothing to the API.
				Config:           config(fmt.Sprintf("  expires_at = %q\n  max_uses = 3\n  max_file_size_bytes = 1000\n  name = \"Send us files\"\n  never_expires = false\n", in60Days)),
				ConfigPlanChecks: action(upload, plancheck.ResourceActionUpdate),
			},
			{
				// To take a limit out means the limit of FileFeed again, and that is another link.
				Config:           config(fmt.Sprintf("  expires_at = %q\n  max_uses = 3\n  name = \"Send us files\"\n", in60Days)),
				ConfigPlanChecks: action(upload, plancheck.ResourceActionDestroyBeforeCreate),
				Check:            resource.ComposeAggregateTestCheckFunc(attribute(upload, "ends_at", &end), attribute(upload, "url", &url)),
			},
			{
				// Without an end of its own the link ends 30 days from now, and it is the same link.
				Config:           config("  max_uses = 3\n  name = \"Send us files\"\n"),
				ConfigPlanChecks: action(upload, plancheck.ResourceActionUpdate),
				Check: func(s *terraform.State) error {
					var now string
					if err := attribute(upload, "ends_at", &now)(s); err != nil {
						return err
					}
					if now >= end {
						return fmt.Errorf("the link ends at %s and not earlier than before, at %s", now, end)
					}
					return resource.TestCheckResourceAttrPtr(upload, "url", &url)(s)
				},
			},
		},
	})
}

// Each change below keeps the address of the link.
func TestAccShareLink_inPlace(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("link in place")
	base := login(t, connection)
	const name = "filefeed_share_link.test"
	in := func(days int) string {
		return time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339)
	}
	in10, in20 := in(10), in(20)
	var id, url string

	step := func(body string, want plancheck.ResourceActionType, ends, maxUses string) resource.TestStep {
		return resource.TestStep{
			Config: b.config(base + "resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n" + body + "}\n"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, want)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: func(s *terraform.State) error {
				if want != plancheck.ResourceActionCreate {
					if err := errors.Join(resource.TestCheckResourceAttrPtr(name, "id", &id)(s), resource.TestCheckResourceAttrPtr(name, "url", &url)(s)); err != nil {
						return err
					}
				}
				if err := errors.Join(attribute(name, "id", &id)(s), attribute(name, "url", &url)(s)); err != nil {
					return err
				}
				return errors.Join(b.linkIs(id, ends, maxUses), b.opens(url, "", ends))
			},
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			step(fmt.Sprintf("  expires_at = %q\n", in10), plancheck.ResourceActionCreate, in10, ""),
			step(fmt.Sprintf("  expires_at = %q\n", in20), plancheck.ResourceActionUpdate, in20, ""),
			step(fmt.Sprintf("  expires_at = %q\n  max_uses = 5\n", in20), plancheck.ResourceActionUpdate, in20, "5"),
			step(fmt.Sprintf("  expires_at = %q\n  max_uses = 4\n", in10), plancheck.ResourceActionUpdate, in10, "4"),
			step("  never_expires = true\n", plancheck.ResourceActionUpdate, "", ""),
			step(fmt.Sprintf("  expires_at = %q\n", in20), plancheck.ResourceActionUpdate, in20, ""),
			// With no end written, it is 30 days from the change.
			step("", plancheck.ResourceActionUpdate, in(30), ""),
			step("  never_expires = true\n", plancheck.ResourceActionUpdate, "", ""),
			step("  never_expires = false\n", plancheck.ResourceActionUpdate, in(30), ""),
		},
	})
	if b.standin != nil {
		if made := len(b.standin.Requests("POST", "/storage-links")); made != 1 {
			t.Errorf("%d links were made, want 1", made)
		}
	}
}

// linkIs checks at the API when a link ends, to ten minutes, and its use limit.
// An empty text stands for none.
func (b *backend) linkIs(id, ends, maxUses string) error {
	link, err := b.api.GetShareLink(context.Background(), id)
	if err != nil {
		return err
	}
	if got := client.JSONValue(link.MaxUses); string(*got) != cmp.Or(maxUses, "null") {
		return fmt.Errorf("the link allows %s uses, want %q", *got, maxUses)
	}
	return near(link.ExpiresAt, ends)
}

// near compares the end that the API gave with the one that a test wants.
func near(got *string, want string) error {
	if got == nil || want == "" {
		if got != nil || want != "" {
			return fmt.Errorf("the link ends at %s, want %q", *client.JSONValue(got), want)
		}
		return nil
	}
	end, errEnd := time.Parse(time.RFC3339, *got)
	wanted, errWanted := time.Parse(time.RFC3339, want)
	if err := errors.Join(errEnd, errWanted); err != nil {
		return err
	}
	if end.Sub(wanted).Abs() > 10*time.Minute {
		return fmt.Errorf("the link ends at %s, want %s", *got, want)
	}
	return nil
}

// A person who changes the link in the dashboard sees it in the next plan, and
// the apply sets what the configuration says. Nothing written about the end means
// that it is not for Terraform to keep.
func TestAccShareLink_drift(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("link drift")
	base := login(t, connection)
	const name = "filefeed_share_link.test"
	in := func(days int) string {
		return time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339)
	}
	in10, in20 := in(10), in(20)
	var id string

	// change is what the other person sends before the step. When the configuration
	// says something about the end, the plan must start from the end that they set.
	step := func(change client.ShareLinkUpdate, body string, want plancheck.ResourceActionType, ends, maxUses string) resource.TestStep {
		checks := action(name, want)
		if change.ExpiresAt != nil && body != "" {
			checks.PreApply = append(checks.PreApply, endBefore{name, *change.ExpiresAt})
		}
		return resource.TestStep{
			PreConfig: func() {
				if change == (client.ShareLinkUpdate{}) {
					return
				}
				if _, err := b.api.UpdateShareLink(t.Context(), id, change); err != nil {
					t.Fatal(err)
				}
			},
			Config:           b.config(base + "resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n" + body + "}\n"),
			ConfigPlanChecks: checks,
			Check: func(s *terraform.State) error {
				if err := attribute(name, "id", &id)(s); err != nil {
					return err
				}
				return b.linkIs(id, ends, maxUses)
			},
		}
	}
	end := func(value any) client.ShareLinkUpdate {
		return client.ShareLinkUpdate{ExpiresAt: client.JSONValue(value)}
	}
	limit := func(value any) client.ShareLinkUpdate {
		return client.ShareLinkUpdate{MaxUses: client.JSONValue(value)}
	}
	const none, create, update = plancheck.ResourceActionNoop, plancheck.ResourceActionCreate, plancheck.ResourceActionUpdate
	written := fmt.Sprintf("  expires_at = %q\n  max_uses = 5\n", in10)
	// The person writes down the end that was set in the dashboard. The state had no
	// expires_at before, so the plan cannot start from one.
	accept := step(end(in20), fmt.Sprintf("  expires_at = %q\n", in20), update, in20, "")
	accept.ConfigPlanChecks = action(name, update)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			step(client.ShareLinkUpdate{}, "", create, in(30), ""),
			step(limit(7), "", update, in(30), ""),
			step(end(in20), "", none, in20, ""),
			step(end(nil), "", none, "", ""),
			step(client.ShareLinkUpdate{}, "  never_expires = false\n", update, in(30), ""),
			step(end(nil), "  never_expires = false\n", update, in(30), ""),
			step(client.ShareLinkUpdate{}, written, update, in10, "5"),
			step(end(in20), written, update, in10, "5"),
			step(end(nil), written, update, in10, "5"),
			step(limit(9), written, update, in10, "5"),
			step(limit(nil), written, update, in10, "5"),
			step(client.ShareLinkUpdate{}, "  never_expires = true\n", update, "", ""),
			step(end(in20), "  never_expires = true\n", update, "", ""),
			accept,
		},
	})
}

// endBefore checks that a plan changes a link from this end, in the attributes
// that a person writes. The end is a time or null, as it was sent to the API.
type endBefore struct {
	name string
	end  json.RawMessage
}

func (c endBefore) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	var want string
	if err := json.Unmarshal(c.end, &want); err != nil {
		resp.Error = err
		return
	}
	for _, change := range req.Plan.ResourceChanges {
		if change.Address != c.name {
			continue
		}
		before, _ := change.Change.Before.(map[string]any)
		after, _ := change.Change.After.(map[string]any)
		if never, written := after["never_expires"].(bool); written && before["never_expires"] != (want == "") {
			resp.Error = fmt.Errorf("the plan starts from never_expires %v and goes to %v, want the end %q before", before["never_expires"], never, want)
		}
		if _, written := after["expires_at"].(string); written {
			if got, _ := before["expires_at"].(string); got != want && !sameTime(got, want) {
				resp.Error = fmt.Errorf("the plan starts from expires_at %q, want the end %q", got, want)
			}
		}
		return
	}
	resp.Error = fmt.Errorf("%s is not in the plan", c.name)
}

// A person who ignores the changes of one attribute keeps what was set in the
// dashboard, also when another attribute would name the new end.
func TestAccShareLink_ignoreChanges(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("link ignore")
	base := login(t, connection)
	in := func(days int) string {
		return time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339)
	}
	in10, in20 := in(10), in(20)
	cases := map[string]struct {
		written string
		ends    []string // what another person sets, one after the other
	}{
		"expires_at":    {fmt.Sprintf("expires_at = %q", in10), []string{in20, "", in10}},
		"never_expires": {"never_expires = true", []string{in20, "", in10}},
	}
	for attributeName, test := range cases {
		t.Run(attributeName, func(t *testing.T) {
			const name = "filefeed_share_link.test"
			var id string
			config := b.config(base + fmt.Sprintf("resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n  %s\n  lifecycle {\n    ignore_changes = [%s]\n  }\n}\n",
				test.written, attributeName))
			steps := []resource.TestStep{{Config: config, Check: attribute(name, "id", &id)}}
			for _, end := range test.ends {
				steps = append(steps, resource.TestStep{
					PreConfig: func() {
						var value any
						if end != "" {
							value = end
						}
						if _, err := b.api.UpdateShareLink(t.Context(), id, client.ShareLinkUpdate{ExpiresAt: client.JSONValue(value)}); err != nil {
							t.Fatal(err)
						}
					},
					Config:           config,
					ConfigPlanChecks: action(name, plancheck.ResourceActionNoop),
					Check:            func(*terraform.State) error { return b.linkIs(id, end, "") },
				})
			}
			if attributeName == "never_expires" {
				// The state keeps never_expires = true, so this end would never be set.
				steps = append(steps, resource.TestStep{
					PreConfig: func() {
						if _, err := b.api.UpdateShareLink(t.Context(), id, client.ShareLinkUpdate{ExpiresAt: client.JSONValue(nil)}); err != nil {
							t.Fatal(err)
						}
					},
					Config:      strings.ReplaceAll(config, test.written, fmt.Sprintf("expires_at = %q", in10)),
					ExpectError: match(`an\s+end\s+and\s+no\s+end`),
				})
			}
			resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories(), Steps: steps})
		})
	}
}

// With ignore_changes on expires_at the plan keeps the old end next to a new
// never_expires = true. The link then gets no end, and the next plan is empty.
func TestAccShareLink_ignoredEnd(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("link ignored end")
	base := login(t, connection)
	const name = "filefeed_share_link.test"
	config := func(end string) string {
		return b.config(base + "resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n  " + end +
			"\n  lifecycle {\n    ignore_changes = [expires_at]\n  }\n}\n")
	}
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			{Config: config(fmt.Sprintf("expires_at = %q", time.Now().Add(10*24*time.Hour).UTC().Format(time.RFC3339))), Check: attribute(name, "id", &id)},
			{
				Config:           config("never_expires = true"),
				ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate),
				Check:            func(*terraform.State) error { return b.linkIs(id, "", "") },
			},
			{Config: config("never_expires = true"), ConfigPlanChecks: action(name, plancheck.ResourceActionNoop)},
		},
	})
}

// A link that has expired, is used up or is locked works again after a change, with the
// address that the person has. What did not change is not sent: the API refuses
// an end that has passed.
func TestAccShareLink_reopen(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	base := login(t, "reopen")
	const name = "filefeed_share_link.test"
	past, later := "2020-01-01T00:00:00Z", time.Now().Add(20*24*time.Hour).UTC().Format(time.RFC3339)
	soon := time.Now().Add(10 * 24 * time.Hour).UTC().Format(time.RFC3339)
	var url string
	edit := func(field string, value any) func() {
		return func() { b.standin.Edit("links", func(_ string, link map[string]any) { link[field] = value }) }
	}
	step := func(before func(), status string, lines ...string) resource.TestStep {
		return resource.TestStep{
			PreConfig: before,
			Config: b.config(base + "resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n" +
				strings.Join(lines, "\n") + "\n}\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(name, "status", status),
				func(s *terraform.State) error {
					if url != "" {
						return resource.TestCheckResourceAttrPtr(name, "url", &url)(s)
					}
					return attribute(name, "url", &url)(s)
				},
			),
		}
	}
	at := func(end string) string { return fmt.Sprintf("expires_at = %q", end) }
	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   writeOnlyChecks(),
		ProtoV6ProviderFactories: factories(),
		Steps: []resource.TestStep{
			step(nil, "active", at(soon), "max_uses = 3"),
			step(edit("useCount", 3), "exhausted", at(soon), "max_uses = 3"),
			step(nil, "active", at(soon), "max_uses = 4"),
			{
				Config:      b.config(base + "resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n" + at(soon) + "\nmax_uses = 2\n}\n"),
				ExpectError: match(`can\s+not\s+be\s+below\s+the\s+3\s+uses`),
			},
			step(edit("status", "locked"), "locked", at(soon), "max_uses = 4"),
			step(nil, "active", at(soon), "max_uses = 4", "password_wo = \"link-Password-1\"", "password_wo_version = 1"),
			step(edit("expiresAt", past), "expired", at(past), "max_uses = 4", "password_wo = \"link-Password-1\"", "password_wo_version = 1"),
			step(nil, "expired", at(past), "max_uses = 9", "password_wo = \"link-Password-1\"", "password_wo_version = 1"),
			step(nil, "active", at(later), "max_uses = 9", "password_wo = \"link-Password-1\"", "password_wo_version = 1"),
		},
	})
}

func TestAccShareLink_password(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("link password")
	base := login(t, connection)
	const name, first, second = "filefeed_share_link.test", "link-Password-1", "link-Password-2"
	var id, url string
	config := func(password string) string {
		return b.config(base + "resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n" + password + "}\n")
	}
	written := func(password string, version int) string {
		return config(fmt.Sprintf("  password_wo = %q\n  password_wo_version = %d\n", password, version))
	}
	// opens checks that the link kept its address and which password it takes now.
	opens := func(password string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			if err := resource.TestCheckResourceAttrPtr(name, "url", &url)(s); err != nil {
				return err
			}
			return b.opens(url, password, time.Now().Add(30*24*time.Hour).Format(time.RFC3339))
		}
	}
	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   writeOnlyChecks(),
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			{Config: written(first, 1), Check: resource.ComposeTestCheckFunc(notInState(first), attribute(name, "id", &id), attribute(name, "url", &url), opens(first))},
			{Config: written(second, 1), ConfigPlanChecks: action(name, plancheck.ResourceActionNoop), Check: opens(first)},
			{Config: written(second, 2), ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate), Check: resource.ComposeTestCheckFunc(notInState(second), opens(second))},
			{Config: config(""), ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate), Check: opens("")},
			{Config: written(first, 3), ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate), Check: opens(first)},
			{
				// Another person takes the password away. The plan sets it again.
				PreConfig: func() {
					if _, err := b.api.UpdateShareLink(t.Context(), id, client.ShareLinkUpdate{Password: client.JSONValue(nil)}); err != nil {
						t.Fatal(err)
					}
				},
				Config: written(first, 3), ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate), Check: opens(first),
			},
		},
	})
	if b.standin != nil {
		sent := []any{}
		for _, call := range append(b.standin.Requests("POST", "/storage-links"), b.standin.Requests("PATCH", "/storage-links")...) {
			if len(call.Body) != 1 && call.Method == "PATCH" {
				t.Errorf("a change of the password sent more than that: %v", slices.Collect(maps.Keys(call.Body)))
			}
			sent = append(sent, call.Body["password"])
		}
		if want := []any{first, second, nil, first, nil, first}; !slices.Equal(sent, want) {
			t.Errorf("got the passwords %v, want %v", sent, want)
		}
	}
}

// opens looks at the page of a link as the person who has the address does: when
// it ends, and that it takes one password only. An empty password means that the
// link has none. The stand-in has no pages, so there it checks nothing.
func (b *backend) opens(url, password, ends string) error {
	if b.standin != nil {
		return nil
	}
	page := b.url + "/public/links/" + url[strings.LastIndex(url, "/")+1:]
	var link struct {
		RequiresPassword bool    `json:"requiresPassword"`
		ExpiresAt        *string `json:"expiresAt"`
	}
	answer, err := http.Get(page) //nolint:gosec // newBackend takes an address on this machine only
	if err != nil {
		return err
	}
	defer func() { _ = answer.Body.Close() }()
	if err := json.NewDecoder(answer.Body).Decode(&link); err != nil {
		return err
	}
	if answer.StatusCode != http.StatusOK || link.RequiresPassword != (password != "") {
		return fmt.Errorf("the page of the link answered %d, and a password is needed: %v", answer.StatusCode, link.RequiresPassword)
	}
	for _, try := range []string{"link-Password-1", "link-Password-2"} {
		list, err := http.Post(page+"/list", "application/json", strings.NewReader(fmt.Sprintf(`{"password":%q}`, try))) //nolint:gosec // as above
		if err != nil {
			return err
		}
		_ = list.Body.Close()
		if let, want := list.StatusCode < 300, password == "" || password == try; let != want {
			return fmt.Errorf("the link answered %d to the password %q, and its password is %q", list.StatusCode, try, password)
		}
	}
	return near(link.ExpiresAt, ends)
}

func TestAccShareLink_validation(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	cases := map[string]struct{ body, want string }{
		"two ends":      {"type = \"share\"\n never_expires = true\n expires_at = \"2030-01-01T00:00:00Z\"", "an end and no end"},
		"size of share": {"type = \"share\"\n max_file_size_bytes = 5", "Only an upload link"},
		"slash first":   {"type = \"upload\"\n path = \"/inbox\"", "no slash at the start"},
		"slash last":    {"type = \"upload\"\n path = \"inbox/\"", "no slash at the start"},
		"bad type":      {"type = \"SHARE\"", "value must be one of"},
		"bad time":      {"type = \"share\"\n expires_at = \"tomorrow\"", "RFC3339|RFC 3339"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(),
				Steps: []resource.TestStep{{
					Config:      b.config("resource \"filefeed_share_link\" \"test\" {\n connection_id = \"x\"\n " + test.body + "\n}\n"),
					PlanOnly:    true,
					ExpectError: match(strings.ReplaceAll(test.want, " ", `\s+`)),
				}},
			})
		})
	}
}

func TestAccForwardingRule(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("forward")
	base := login(t, connection)
	const name = "filefeed_forwarding_rule.test"
	const secret, password = "s3-Secret-1", "sftp-Password-1"
	keyID := func(last string) string { return "AKIA" + strings.Repeat("A", 15) + last }

	config := func(rule, body string) string {
		return b.config(base + fmt.Sprintf("resource \"filefeed_forwarding_rule\" \"test\" {\n  name = %q\n  connection_id = filefeed_connection.test.id\n%s}\n", rule, body))
	}
	s3 := func(prefix, key string, version int) string {
		return fmt.Sprintf("  s3 = {\n    bucket = \"acme-lake\"\n    region = \"eu-central-1\"\n    prefix = %q\n    access_key_id = %q\n    secret_access_key_wo = %q\n    secret_access_key_wo_version = %d\n  }\n", prefix, key, secret, version)
	}
	sftp := func(host, dir string) string {
		return fmt.Sprintf("  sftp = {\n    host = %q\n    username = \"acme\"\n    remote_dir = %q\n    password_wo = %q\n    credentials_wo_version = 1\n  }\n", host, dir, password)
	}
	updated := action(name, plancheck.ResourceActionUpdate)
	var id string

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   writeOnlyChecks(),
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			{
				Config: config("to s3", s3("/filefeed/acme", keyID("A"), 1)+"  path_prefix = \"inbox/\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					attribute(name, "id", &id),
					resource.TestCheckResourceAttr(name, "enabled", "true"),
					resource.TestCheckResourceAttr(name, "s3.prefix", "/filefeed/acme"),
					notInState(secret),
				),
			},
			{Config: config("renamed", s3("/filefeed/acme", keyID("A"), 1)+"  enabled = false\n"), ConfigPlanChecks: updated},
			{Config: config("renamed", s3("other", keyID("B"), 1)), ConfigPlanChecks: updated},
			{Config: config("renamed", s3("other", keyID("B"), 2)), ConfigPlanChecks: updated},
			{
				Config:           config("to sftp", sftp("Example.com", "/in/")),
				ConfigPlanChecks: updated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(name, "id", &id),
					resource.TestCheckResourceAttr(name, "sftp.port", "22"),
					resource.TestCheckNoResourceAttr(name, "s3.bucket"),
					notInState(password),
				),
			},
			{Config: config("to sftp", sftp("www.example.com", "/in/")), ConfigPlanChecks: updated},
		},
	})

	if b.standin != nil {
		// The secret goes out with the create, with a new account, with a new
		// number and with a new server. A new name does not carry it.
		var got []string
		for _, call := range b.standin.Requests("PATCH", "/storage-forwarding/rules") {
			block, _ := call.Body["s3"].(map[string]any)
			if block == nil {
				block, _ = call.Body["sftp"].(map[string]any)
			}
			got = append(got, fmt.Sprint(block["secretAccessKey"] == secret || block["password"] == password))
		}
		if want := "false true true true true"; strings.Join(got, " ") != want {
			t.Errorf("which updates carried the secret: got %v, want %s", got, want)
		}
	}
}

func TestAccForwardingRule_validation(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	const s3 = "s3 = {\n bucket = \"b\"\n region = \"eu-central-1\"\n access_key_id = \"x\"\n secret_access_key_wo = \"s\"\n secret_access_key_wo_version = 1\n }\n"
	sftp := func(secrets string) string {
		return "sftp = {\n host = \"h.example\"\n username = \"u\"\n credentials_wo_version = 1\n" + secrets + "\n }\n"
	}
	cases := map[string]struct{ body, want, name string }{
		"no destination":              {"", "one (and only one)? ?of", ""},
		"both destinations":           {s3 + sftp("password_wo = \"p\""), "one (and only one)? ?of", ""},
		"no credentials":              {sftp(""), "needs one way to sign in", ""},
		"password and key":            {sftp("password_wo = \"p\"\n private_key_wo = \"k\""), "needs one way to sign in", ""},
		"passphrase, no key":          {sftp("password_wo = \"p\"\n passphrase_wo = \"k\""), "no key for this passphrase", ""},
		"path starts with / ":         {s3 + "path_prefix = \"/inbox\"\n", "must not start with a slash", ""},
		"space that JavaScript trims": {s3 + "path_prefix = \"in\"\n", "A space at the start or the end", "rule\u00a0"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   writeOnlyChecks(),
				ProtoV6ProviderFactories: factories(),
				Steps: []resource.TestStep{{
					Config:      b.config("resource \"filefeed_forwarding_rule\" \"test\" {\n name = \"" + cmp.Or(test.name, "x") + "\"\n connection_id = \"x\"\n " + test.body + "}\n"),
					PlanOnly:    true,
					ExpectError: match("(?is)" + strings.ReplaceAll(test.want, " ", `\s*`)),
				}},
			})
		})
	}
}

// A login and a rule that were made in the dashboard come under Terraform. The
// credentials cannot be read back, so the import sends the ones of the configuration.
func TestAccImport_sendsCredentials(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	name := accName("import")
	connection, err := b.api.CreateConnection(t.Context(), client.ConnectionCreate{Name: name, Password: "old-Password-1"})
	if err != nil {
		t.Fatal(err)
	}
	keyID := "AKIA" + strings.Repeat("A", 16)
	rule, err := b.api.CreateForwardingRule(t.Context(), client.ForwardingRuleBody{
		Name: "by hand", ConnectionID: connection.ID, Enabled: true, DestinationType: client.DestinationS3,
		S3: &client.S3Destination{Bucket: "acme-lake", Region: "eu-central-1", Prefix: "a", AccessKeyID: keyID, SecretAccessKey: "old"},
	})
	if err != nil {
		t.Fatal(err)
	}
	const newPassword, newSecret = "new-Password-1", "new-Secret-1"
	config := b.config(fmt.Sprintf(`
import {
  to = filefeed_connection.test
  id = %q
}
import {
  to = filefeed_forwarding_rule.test
  id = %q
}
resource "filefeed_connection" "test" {
  name                = %q
  password_wo         = %q
  password_wo_version = 1
}
resource "filefeed_forwarding_rule" "test" {
  name          = "by hand"
  connection_id = filefeed_connection.test.id
  s3 = {
    bucket                       = "acme-lake"
    region                       = "eu-central-1"
    prefix                       = "a"
    access_key_id                = %q
    secret_access_key_wo         = %q
    secret_access_key_wo_version = 1
  }
}
`, connection.ID, rule.ID, name, newPassword, keyID, newSecret))

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   writeOnlyChecks(),
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(name),
		Steps: []resource.TestStep{{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("filefeed_connection.test", plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction("filefeed_forwarding_rule.test", plancheck.ResourceActionUpdate),
			}},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("filefeed_connection.test", "id", connection.ID),
				resource.TestCheckResourceAttr("filefeed_forwarding_rule.test", "id", rule.ID),
			),
			PostApplyFunc: func() {
				signIn(t, *connection.Username, ssh.Password(newPassword), true)
				signIn(t, *connection.Username, ssh.Password("old-Password-1"), false)
			},
		}},
	})
	if b.standin != nil {
		password := b.standin.Requests("PATCH", "/connections")[0].Body["awsPassword"]
		s3, _ := b.standin.Requests("PATCH", "/storage-forwarding/rules")[0].Body["s3"].(map[string]any)
		if password != newPassword || s3["secretAccessKey"] != newSecret {
			t.Error("the credentials of the configuration were not sent")
		}
	}
}

// Inside a module every value is a variable, and none is known while Terraform
// validates. The secret comes from an ephemeral variable, as from a vault.
func TestAccForwardingRule_variables(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("variables")
	config := b.config(login(t, connection) + `
variable "secret" {
  type      = string
  ephemeral = true
  default   = "from-a-vault"
}
variable "sftp" {
  type    = object({ host = string, username = string, credentials_wo_version = number })
  default = { host = "example.com", username = "acme", credentials_wo_version = 1 }
}
variable "s3" {
  type    = object({ bucket = string, region = string, access_key_id = string, secret_access_key_wo_version = number })
  default = { bucket = "acme-lake", region = "eu-central-1", access_key_id = "AKIA` + strings.Repeat("A", 16) + `", secret_access_key_wo_version = 1 }
}
resource "filefeed_forwarding_rule" "s3" {
  name          = "s3"
  connection_id = filefeed_connection.test.id
  s3            = merge(var.s3, { secret_access_key_wo = var.secret })
}
resource "filefeed_forwarding_rule" "sftp" {
  name          = "sftp"
  connection_id = filefeed_connection.test.id
  sftp          = merge(var.sftp, { password_wo = var.secret })
}
`)
	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   writeOnlyChecks(),
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			{Config: config, Check: notInState("from-a-vault")},
			{Config: config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}

// While a feature is off, its routes answer 404. The provider must not take that
// for a resource that is gone, or it would be lost and go on working.
func TestAccFeatureOff(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	base := login(t, "feature off")
	cases := map[client.Feature]string{
		client.FeatureShareLinks:   "resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n}\n",
		client.FeatureUploadEvents: "resource \"filefeed_webhook\" \"test\" {\n  name = \"feature\"\n  url = \"https://example.com\"\n}\nresource \"filefeed_upload_subscription\" \"test\" {\n  webhook_id = filefeed_webhook.test.id\n}\n",
		client.FeatureForwarding:   "resource \"filefeed_forwarding_rule\" \"test\" {\n  name = \"x\"\n  connection_id = filefeed_connection.test.id\n  s3 = {\n    bucket = \"b\"\n    region = \"eu-central-1\"\n    access_key_id = \"x\"\n    secret_access_key_wo = \"s\"\n    secret_access_key_wo_version = 1\n  }\n}\n",
	}
	for feature, body := range cases {
		t.Run(string(feature), func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   writeOnlyChecks(),
				ProtoV6ProviderFactories: factories(),
				Steps: []resource.TestStep{
					{Config: b.config(base + body)},
					{
						PreConfig:   func() { b.standin.SetFeature(string(feature), false) },
						Config:      b.config(base + body),
						ExpectError: match(`feature\s+is\s+off\s+for\s+the\s+workspace`),
					},
					{
						PreConfig:        func() { b.standin.SetFeature(string(feature), true) },
						Config:           b.config(base + body),
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
					},
				},
			})
		})
	}
}

// A 404 does not always mean that a resource is gone. Each resource must stay in
// the state then, or it goes on working and nobody looks after it.
func TestAccNotGone(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	// What the resources hang on is made outside of Terraform, so the error of a
	// step can only come from the one resource in the configuration.
	connection, err := b.api.CreateConnection(t.Context(), client.ConnectionCreate{Name: accName("kept"), PublicKeys: newKey(t, "").public})
	if err != nil {
		t.Fatal(err)
	}
	webhook, err := b.api.CreateWebhook(t.Context(), client.WebhookBody{Name: accName("kept"), URL: "https://example.com", IsActive: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(b.api.DeleteWebhook(context.Background(), webhook.ID), b.api.DeleteConnection(context.Background(), connection.ID)); err != nil {
			t.Error(err)
		}
	})
	resources := map[string]func() string{
		"connection": func() string { return login(t, accName("kept")) },
		"webhook": func() string {
			return fmt.Sprintf("resource \"filefeed_webhook\" \"test\" {\n  name = %q\n  url = \"https://example.com\"\n}\n", accName("kept"))
		},
		"upload_subscription": func() string {
			return fmt.Sprintf("resource \"filefeed_upload_subscription\" \"test\" {\n  webhook_id = %q\n}\n", webhook.ID)
		},
		"share_link": func() string {
			return fmt.Sprintf("resource \"filefeed_share_link\" \"test\" {\n  connection_id = %q\n  type = \"share\"\n}\n", connection.ID)
		},
		"forwarding_rule": func() string { return rule(connection.ID, "kept") },
	}
	cases := map[string]struct{ url, key, want string }{
		"key of another workspace": {b.url, b.otherKey, "belongs to another workspace"},
		"key of a scoped user":     {b.url, b.scopedKey, "key of a workspace admin"},
		"wrong address":            {b.url + "/v1", b.key, "Could not check whether the resource is gone"},
	}
	for kind, body := range resources {
		// With the refresh it is the read that gets the 404, and without it the delete.
		for _, refresh := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, refresh %v", kind, refresh), func(t *testing.T) {
				body := body()
				good := b.config(body)
				steps := []resource.TestStep{{Config: good}}
				for name, test := range cases {
					if test.key == "" {
						t.Logf("%s: not tested, it needs one more API key", name)
						continue
					}
					steps = append(steps, resource.TestStep{
						Config:      (&backend{url: test.url, key: test.key}).config(body),
						Destroy:     !refresh,
						ExpectError: match(strings.ReplaceAll(test.want, " ", `\s+`)),
					})
				}
				steps = append(steps, resource.TestStep{Config: good,
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}})
				resource.Test(t, resource.TestCase{
					TerraformVersionChecks:   writeOnlyChecks(),
					ProtoV6ProviderFactories: factories(),
					AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: !refresh}},
					Steps:                    steps,
				})
			})
		}
	}
}

// rule is a forwarding rule to S3.
func rule(connectionID, name string) string {
	return fmt.Sprintf(`
resource "filefeed_forwarding_rule" "test" {
  name          = %q
  connection_id = %q
  s3 = {
    bucket                       = "acme-lake"
    region                       = "eu-central-1"
    access_key_id                = "AKIA`+strings.Repeat("A", 16)+`"
    secret_access_key_wo         = "s"
    secret_access_key_wo_version = 1
  }
}
`, name, connectionID)
}

// When the answer to a create is lost, the person must hear that the resource
// may exist: a second run would make a second one.
func TestAccLostAnswer(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	id := b.standin.AddConnection("lost answer", "SFTP", true)
	cases := map[string]struct{ route, body string }{
		"connections":   {"/connections", login(t, "lost")},
		"webhooks":      {"/webhooks", "resource \"filefeed_webhook\" \"test\" {\n  name = \"lost\"\n  url = \"https://example.com\"\n}\n"},
		"links":         {"/storage-links", fmt.Sprintf("resource \"filefeed_share_link\" \"test\" {\n  connection_id = %q\n  type = \"share\"\n}\n", id)},
		"rules":         {"/storage-forwarding", rule(id, "lost")},
		"subscriptions": {"/storage-events", fmt.Sprintf("resource \"filefeed_upload_subscription\" \"test\" {\n  webhook_id = %q\n}\n", addWebhook(t, b))},
	}
	for kind, test := range cases {
		t.Run(kind, func(t *testing.T) {
			before := b.standin.Count(kind)
			b.standin.LoseAnswer("POST", test.route)
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   writeOnlyChecks(),
				ProtoV6ProviderFactories: factories(),
				Steps:                    []resource.TestStep{{Config: b.config(test.body), ExpectError: match(`may\s+have\s+made\s+it\s+all\s+the\s+same`)}},
			})
			if got := b.standin.Count(kind); got != before+1 {
				t.Errorf("got %d %s, want %d: the test wants the work done and the answer lost", got, kind, before+1)
			}
		})
	}
}

func addWebhook(t *testing.T, b *backend) string {
	t.Helper()
	webhook, err := b.api.CreateWebhook(t.Context(), client.WebhookBody{Name: accName("hook"), URL: "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return webhook.ID
}

// Inside a module the optional values are variables that may be null, and they
// are not known while Terraform validates.
func TestAccShareLink_variables(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("link variables")
	config := b.config(login(t, connection) + `
variable "nothing" {
  type    = string
  default = null
}
resource "filefeed_share_link" "size" {
  connection_id       = filefeed_connection.test.id
  type                = "share"
  max_file_size_bytes = var.nothing
}
resource "filefeed_share_link" "end" {
  connection_id = filefeed_connection.test.id
  type          = "share"
  never_expires = true
  expires_at    = var.nothing
}
`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{{Config: config, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttrSet("filefeed_share_link.size", "ends_at"),
			resource.TestCheckNoResourceAttr("filefeed_share_link.end", "ends_at"),
		)}},
	})
}

// A value that is known only during the apply can turn out to be true, so the
// plan must not promise the end that the link has now.
func TestAccShareLink_unknownEnd(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	connection := accName("unknown end")
	base := login(t, connection)
	const name = "filefeed_share_link.test"
	link := func(end string) string {
		return b.config(base + "resource \"filefeed_share_link\" \"test\" {\n  connection_id = filefeed_connection.test.id\n  type = \"share\"\n" + end + "}\n")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(connection),
		Steps: []resource.TestStep{
			{Config: link("")},
			{
				Config:           link("  never_expires = terraform_data.end.output\n") + "resource \"terraform_data\" \"end\" {\n  input = true\n}\n",
				ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate),
				Check:            resource.TestCheckNoResourceAttr(name, "ends_at"),
			},
			{
				// It turns out to be what it was, so there is nothing to send.
				Config:           link("  never_expires = terraform_data.again.output\n") + "resource \"terraform_data\" \"again\" {\n  input = true\n}\n",
				ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate),
				Check:            resource.TestCheckNoResourceAttr(name, "ends_at"),
			},
		},
	})
	if b.standin != nil {
		if sent := len(b.standin.Requests("PATCH", "/storage-links")); sent != 1 {
			t.Errorf("%d changes were sent, want 1", sent)
		}
	}
}

// Each resource that was deleted in the dashboard is made again.
func TestAccGone(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	config := b.config(login(t, "gone") + `
resource "filefeed_webhook" "test" {
  name = "gone"
  url  = "https://example.com"
}
resource "filefeed_upload_subscription" "test" {
  webhook_id = filefeed_webhook.test.id
}
resource "filefeed_forwarding_rule" "test" {
  name          = "x"
  connection_id = filefeed_connection.test.id
  s3 = {
    bucket                       = "b"
    region                       = "eu-central-1"
    access_key_id                = "x"
    secret_access_key_wo         = "s"
    secret_access_key_wo_version = 1
  }
}
`)
	forget := func(kind string) func() { return func() { b.standin.Forget(kind) } }
	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   writeOnlyChecks(),
		ProtoV6ProviderFactories: factories(),
		Steps: []resource.TestStep{
			{Config: config},
			{PreConfig: forget("subscriptions"), Config: config, ConfigPlanChecks: action("filefeed_upload_subscription.test", plancheck.ResourceActionCreate)},
			{PreConfig: forget("rules"), Config: config, ConfigPlanChecks: action("filefeed_forwarding_rule.test", plancheck.ResourceActionCreate)},
			{PreConfig: forget("webhooks"), Config: config, ConfigPlanChecks: action("filefeed_webhook.test", plancheck.ResourceActionCreate)},
		},
	})
	for _, kind := range []string{"connections", "webhooks", "subscriptions", "rules"} {
		if left := b.standin.Count(kind); left != 0 {
			t.Errorf("%d %s are left after the destroy", left, kind)
		}
	}
}

func TestAccDataSources(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	name := accName("data")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(name),
		Steps: []resource.TestStep{
			{
				Config: b.config(login(t, name) + `
data "filefeed_account" "test" {}
data "filefeed_connection" "by_name" {
  name       = filefeed_connection.test.name
  depends_on = [filefeed_connection.test]
}
data "filefeed_connection" "by_id" {
  id = filefeed_connection.test.id
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.filefeed_account.test", "workspace_id"),
					resource.TestCheckResourceAttrSet("data.filefeed_account.test", "plan"),
					resource.TestCheckResourceAttr("data.filefeed_account.test", "limits.connections", "5"),
					resource.TestCheckResourceAttr("data.filefeed_account.test", "features.share_links", "true"),
					// Only the production API has the host that the provider knows.
					resource.TestCheckNoResourceAttr("data.filefeed_account.test", "sftp_host"),
					resource.TestCheckResourceAttrPair("data.filefeed_connection.by_name", "id", "filefeed_connection.test", "id"),
					resource.TestCheckResourceAttrPair("data.filefeed_connection.by_id", "username", "filefeed_connection.test", "username"),
					resource.TestCheckResourceAttrPair("data.filefeed_connection.by_id", "host", "filefeed_connection.test", "host"),
					resource.TestCheckResourceAttr("data.filefeed_connection.by_id", "hosted_sftp", "true"),
				),
			},
			{
				Config:      b.config("data \"filefeed_connection\" \"none\" {\n  name = \"no such name\"\n}\n"),
				ExpectError: match(`no\s+connection\s+with\s+the\s+name`),
			},
		},
	})
}

func TestAccProvider_badKey(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []resource.TestStep{
			{
				Config:      fmt.Sprintf("provider \"filefeed\" {\n  base_url = %q\n  api_key = \"wrong\"\n}\ndata \"filefeed_account\" \"test\" {}\n", b.url),
				ExpectError: match(`API\s+key\s+was\s+not\s+accepted`),
			},
			{
				Config:      "provider \"filefeed\" {\n  base_url = \"http://api.example.com\"\n  api_key = \"x\"\n}\ndata \"filefeed_account\" \"test\" {}\n",
				ExpectError: match(`must\s+use\s+https`),
			},
		},
	})
}
