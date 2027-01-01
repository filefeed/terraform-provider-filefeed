package provider

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"golang.org/x/crypto/ssh"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
)

const connectionName = "filefeed_connection.test"

func TestAccConnection_keys(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	first, second := newKey(t, "partner@example.com"), newKey(t, "")
	name, renamed := accName("keys"), accName("renamed")
	var id, user string

	config := func(name string, more string, keys ...string) string {
		quoted := make([]string, len(keys))
		for i, key := range keys {
			quoted[i] = fmt.Sprintf("%q", key)
		}
		return b.config(fmt.Sprintf("resource \"filefeed_connection\" \"test\" {\n  name = %q\n  ssh_public_keys = [%s]\n%s}\n",
			name, strings.Join(quoted, ", "), more))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(name, renamed),
		Steps: []resource.TestStep{
			{
				// A key that was read with file() ends with a line break.
				Config: config(name, "", first.public+"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					attribute(connectionName, "id", &id),
					attribute(connectionName, "username", &user),
					resource.TestCheckResourceAttrSet(connectionName, "host"),
					resource.TestCheckResourceAttr(connectionName, "port", "22"),
					resource.TestCheckResourceAttrSet(connectionName, "created_at"),
					resource.TestCheckNoResourceAttr(connectionName, "ip_allowlist"),
				),
				PostApplyFunc: func() {
					signIn(t, user, ssh.PublicKeys(first.signer), true)
					signIn(t, user, ssh.PublicKeys(second.signer), false)
				},
			},
			{
				// The same key without the line break is no change.
				Config:           config(name, "", first.public),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: config(name, "  ip_allowlist = [\"203.0.113.0/24\", \"2001:db8::1\"]\n", first.public, second.public),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(connectionName, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(connectionName, "ssh_public_keys.#", "2"),
					resource.TestCheckResourceAttr(connectionName, "ip_allowlist.#", "2"),
				),
				PostApplyFunc: func() { signIn(t, user, ssh.PublicKeys(second.signer), false) },
			},
			{
				// The allow list goes, the first key goes, and the name changes.
				Config: config(renamed, "", second.public),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(connectionName, "id", &id),
					resource.TestCheckResourceAttrPtr(connectionName, "username", &user),
					resource.TestCheckNoResourceAttr(connectionName, "ip_allowlist"),
				),
				PostApplyFunc: func() {
					signIn(t, user, ssh.PublicKeys(second.signer), true)
					signIn(t, user, ssh.PublicKeys(first.signer), false)
				},
			},
			{
				// An import of this login is no change, with the line break of a file too.
				Config:          config(renamed, "", second.public+"\n"),
				ResourceName:    connectionName,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
			},
		},
	})
	signIn(t, user, ssh.PublicKeys(second.signer), false)
}

func TestAccConnection_password(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := newKey(t, "")
	name := accName("password")
	var user string
	const firstPassword, secondPassword = "first-Password-1", "second-Password-2"

	config := func(body string) string {
		return b.config(fmt.Sprintf("resource \"filefeed_connection\" \"test\" {\n  name = %q\n%s}\n", name, body))
	}
	password := func(value string, version int) string {
		return fmt.Sprintf("  password_wo = %q\n  password_wo_version = %d\n", value, version)
	}

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   writeOnlyChecks(),
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(name),
		Steps: []resource.TestStep{
			{
				Config: config(password(firstPassword, 1)),
				Check: resource.ComposeAggregateTestCheckFunc(
					attribute(connectionName, "username", &user),
					resource.TestCheckNoResourceAttr(connectionName, "password_wo"),
					notInState(firstPassword),
				),
				PostApplyFunc: func() {
					signIn(t, user, ssh.Password(firstPassword), true)
					signIn(t, user, ssh.Password(secondPassword), false)
				},
			},
			{
				// A new password with the old number is not sent: Terraform cannot see it.
				Config:           config(password(secondPassword, 1)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: config(password(secondPassword, 2)),
				Check:  notInState(secondPassword),
				PostApplyFunc: func() {
					signIn(t, user, ssh.Password(secondPassword), true)
					signIn(t, user, ssh.Password(firstPassword), false)
				},
			},
			{
				// A key next to the password, and the password stays.
				Config: config(password(secondPassword, 2) + fmt.Sprintf("  ssh_public_keys = [%q]\n", key.public)),
				PostApplyFunc: func() {
					signIn(t, user, ssh.PublicKeys(key.signer), true)
					signIn(t, user, ssh.Password(secondPassword), true)
				},
			},
			{
				Config:      config(fmt.Sprintf("  ssh_public_keys = [%q]\n", key.public)),
				ExpectError: match("password of a login cannot be removed"),
			},
			{
				Config:        config(password(secondPassword, 2)),
				PostApplyFunc: func() { signIn(t, user, ssh.PublicKeys(key.signer), false) },
			},
		},
	})

	if b.standin != nil {
		var sent []any
		for _, call := range append(b.standin.Requests("POST", "/connections"), b.standin.Requests("PATCH", "/connections")...) {
			if value, there := call.Body["awsPassword"]; there {
				sent = append(sent, value)
			}
		}
		if len(sent) != 2 || sent[0] != firstPassword || sent[1] != secondPassword {
			t.Errorf("each password must be sent once, got %d values", len(sent))
		}
	}
}

// A change in the dashboard shows up as a change, and the next apply undoes it.
func TestAccConnection_drift(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	key, other := newKey(t, ""), newKey(t, "")
	config := b.config(fmt.Sprintf("resource \"filefeed_connection\" \"test\" {\n  name = \"drift\"\n  ssh_public_keys = [%q]\n  ip_allowlist = [\"203.0.113.7\"]\n}\n", key.public))

	edit := func(field string, value any) func() {
		return func() { b.standin.Edit("connections", func(_ string, c map[string]any) { c[field] = value }) }
	}
	updated := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(connectionName, plancheck.ResourceActionUpdate)}}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []resource.TestStep{
			{Config: config},
			{PreConfig: edit("ipWhitelist", nil), Config: config, ConfigPlanChecks: updated},
			{PreConfig: edit("ipWhitelist", "[]"), Config: config, ConfigPlanChecks: updated},
			{PreConfig: edit("ipWhitelist", []string{"198.51.100.1"}), Config: config, ConfigPlanChecks: updated},
			{PreConfig: edit("awsPublicKey", key.public+"\n"+other.public), Config: config, ConfigPlanChecks: updated},
			{PreConfig: edit("name", "other name"), Config: config, ConfigPlanChecks: updated},
			{
				PreConfig: func() { b.standin.Forget("connections") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(connectionName, plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

func TestAccConnection_refusesImportOfOtherKinds(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	inbox := b.standin.AddConnection("inbox", "EMAIL", false)
	own := b.standin.AddConnection("own server", "SFTP", false)
	config := func(id string) string {
		return b.config(fmt.Sprintf("import {\n  to = filefeed_connection.test\n  id = %q\n}\nresource \"filefeed_connection\" \"test\" {\n  name = \"x\"\n  ssh_public_keys = [%q]\n}\n",
			id, newKey(t, "").public))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []resource.TestStep{
			{Config: config(inbox), ExpectError: match(`not\s+a\s+hosted\s+SFTP\s+login`)},
			{Config: config(own), ExpectError: match(`not\s+a\s+hosted\s+SFTP\s+login`)},
			{Config: config("nope"), ExpectError: match(`(?i)non-existent`)},
		},
	})
}

func TestAccConnection_validation(t *testing.T) {
	t.Parallel()
	b := needsStandin(t)
	key := newKey(t, "one").public
	sameKey := strings.TrimSuffix(key, "one") + "two"
	keyLine := fmt.Sprintf("  ssh_public_keys = [%q]\n", key)

	cases := map[string]struct{ body, want string }{
		"no credentials":       {"", "At least one of these attributes"},
		"empty keys":           {"  ssh_public_keys = []\n", "list of keys is empty"},
		"private key":          {"  ssh_public_keys = [\"-----BEGIN OPENSSH PRIVATE KEY-----\"]\n", "This is a private key"},
		"same key twice":       {fmt.Sprintf("  ssh_public_keys = [%q, %q]\n", key, sameKey), "same SSH public key is there twice"},
		"two keys in one":      {fmt.Sprintf("  ssh_public_keys = [%q]\n", key+"\n"+key), "more than one line"},
		"cut key":              {fmt.Sprintf("  ssh_public_keys = [%q]\n", key[:40]), "Not an SSH public key"},
		"empty allow list":     {keyLine + "  ip_allowlist = []\n", "let every address in"},
		"bad address":          {keyLine + "  ip_allowlist = [\"10.0.0.300\"]\n", "neither an address"},
		"address with zone":    {keyLine + "  ip_allowlist = [\"fe80::1%eth0\"]\n", "neither an address"},
		"version and no value": {keyLine + "  password_wo_version = 1\n", "must be configured together"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(),
				Steps: []resource.TestStep{{
					Config:      b.config("resource \"filefeed_connection\" \"test\" {\n  name = \"x\"\n" + test.body + "}\n"),
					PlanOnly:    true,
					ExpectError: match(strings.ReplaceAll(test.want, " ", `\s+`)),
				}},
			})
		})
	}
	if calls := b.standin.Requests("POST", "/"); len(calls) != 0 {
		t.Errorf("a configuration that is refused must not reach the API, got %d calls", len(calls))
	}
}

// A key and an address that another resource makes are not known in the plan.
func TestAccConnection_unknownValues(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	name := accName("unknown")
	config := func(addresses string) string {
		return b.config(fmt.Sprintf(`
resource "terraform_data" "key" {
  input = %[2]q
}
resource "terraform_data" "addresses" {
  input = %[3]s
}
resource "filefeed_connection" "test" {
  name            = %[1]q
  ssh_public_keys = [terraform_data.key.output]
  ip_allowlist    = terraform_data.addresses.output
}
`, name, newKey(t, "").public, addresses))
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(name),
		Steps: []resource.TestStep{
			// The list turns out to be empty during the apply. It must not open the login to everybody.
			{Config: config("tolist([])"), ExpectError: match(`let\s+every\s+address\s+in`)},
			{
				Config: config("[\"203.0.113.7\"]"),
				Check:  resource.TestCheckResourceAttr(connectionName, "ip_allowlist.#", "1"),
			},
		},
	})
	if b.standin != nil {
		for _, call := range b.standin.Requests("POST", "/connections") {
			if call.Body["ipWhitelist"] == nil {
				t.Error("a connection was made with no allow list")
			}
		}
	}
}

// The error of the API reaches the person, and a name clash creates nothing.
func TestAccConnection_nameIsTaken(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	name := accName("taken")
	key := newKey(t, "").public
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(name),
		Steps: []resource.TestStep{{
			Config: b.config(fmt.Sprintf(`
resource "filefeed_connection" "test" {
  name            = %[1]q
  ssh_public_keys = [%[2]q]
}
resource "filefeed_connection" "again" {
  name            = filefeed_connection.test.name
  ssh_public_keys = filefeed_connection.test.ssh_public_keys
  depends_on      = [filefeed_connection.test]
}
`, name, key)),
			ExpectError: match(`already\s+exists`),
		}},
	})
}

// A login that was made with a password keeps it after an import. The plan cannot
// show that, so the docs say how to end it, and this is that way.
func TestAccConnection_importedPassword(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	name, key := accName("imported"), newKey(t, "")
	made, err := b.api.CreateConnection(t.Context(), client.ConnectionCreate{Name: name, Password: "old-Password-1", PublicKeys: key.public})
	if err != nil {
		t.Fatal(err)
	}
	config := func(password string) string {
		return b.config(fmt.Sprintf("resource \"filefeed_connection\" \"test\" {\n  name = %q\n  ssh_public_keys = [%q]\n%s}\n", name, key.public, password))
	}
	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   writeOnlyChecks(),
		ProtoV6ProviderFactories: factories(),
		CheckDestroy:             b.destroyed(name),
		Steps: []resource.TestStep{
			{
				Config:        config("") + fmt.Sprintf("import {\n  to = filefeed_connection.test\n  id = %q\n}\n", made.ID),
				PostApplyFunc: func() { signIn(t, *made.Username, ssh.Password("old-Password-1"), true) },
			},
			{
				Config: config("  password_wo = \"nobody-Has-This-1\"\n  password_wo_version = 1\n"),
				PostApplyFunc: func() {
					signIn(t, *made.Username, ssh.Password("old-Password-1"), false)
					signIn(t, *made.Username, ssh.PublicKeys(key.signer), true)
				},
			},
		},
	})
}
