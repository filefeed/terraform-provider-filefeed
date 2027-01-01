package provider

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/ssh"
)

const maxSSHPublicKeys = 10

var sshKeyTypes = []string{
	"ssh-ed25519",
	"ssh-rsa",
	"ecdsa-sha2-nistp256",
	"ecdsa-sha2-nistp384",
	"ecdsa-sha2-nistp521",
}

// cleanSSHKey is the form in which the API stores a key line: one space between
// the parts and none around them. A key that was read with file() ends with a
// line break, and that is no change.
func cleanSSHKey(line string) string {
	return strings.Join(strings.Fields(line), " ")
}

// sshKeyIdentity is the key without its comment. The API keeps one line per key.
func sshKeyIdentity(line string) string {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return strings.Join(fields, " ")
	}
	return fields[0] + " " + fields[1]
}

// sshKeyProblem says why a text is not one public key line, or answers "". It
// never repeats the text: it can be a private key that was pasted by mistake.
func sshKeyProblem(text string) string {
	if strings.Contains(text, "PRIVATE KEY") || strings.Contains(text, "PuTTY-User-Key-File") {
		return "This is a private key. Use the public key, the content of the .pub file, and keep the private key to yourself."
	}
	line := strings.TrimSpace(text)
	if line == "" {
		return "The key is empty."
	}
	if strings.ContainsAny(line, "\r\n") {
		return "One entry holds one key, and this text has more than one line. " +
			"Split a file with several keys: split(\"\\n\", trimspace(file(\"keys.pub\")))."
	}
	fields := strings.Fields(line)
	if !slices.Contains(sshKeyTypes, fields[0]) {
		return "The text must start with a supported key type, as in \"ssh-ed25519 AAAA... comment\". Supported types: " +
			strings.Join(sshKeyTypes, ", ") + "."
	}
	if len(fields) < 2 {
		return "There is a key type and no key after it."
	}
	blob, err := base64.StdEncoding.Strict().DecodeString(fields[1])
	if err != nil {
		return "The key is not valid base64. It may be cut off."
	}
	key, err := ssh.ParsePublicKey(blob)
	if err != nil {
		return "The key is not complete. It may be cut off."
	}
	if key.Type() != fields[0] {
		return "The line says " + fields[0] + ", and the key after it is of the type " + key.Type() + "."
	}
	return ""
}

type sshKeysValidator struct{}

func (sshKeysValidator) Description(context.Context) string {
	return fmt.Sprintf("1 to %d SSH public keys in OpenSSH format, each key once", maxSSHPublicKeys)
}

func (v sshKeysValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (sshKeysValidator) ValidateSet(_ context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	elements := req.ConfigValue.Elements()
	if len(elements) == 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "The list of keys is empty",
			"Leave ssh_public_keys out when the login has no key.")
		return
	}
	if len(elements) > maxSSHPublicKeys {
		resp.Diagnostics.AddAttributeError(req.Path, "Too many SSH public keys",
			fmt.Sprintf("A login takes at most %d keys, and this list has %d.", maxSSHPublicKeys, len(elements)))
	}
	seen := map[string]bool{}
	for _, element := range elements {
		key, ok := element.(types.String)
		if !ok || key.IsUnknown() {
			continue
		}
		if problem := sshKeyProblem(key.ValueString()); problem != "" {
			resp.Diagnostics.AddAttributeError(req.Path, "Not an SSH public key", problem)
			continue
		}
		identity := sshKeyIdentity(key.ValueString())
		if seen[identity] {
			resp.Diagnostics.AddAttributeError(req.Path, "The same SSH public key is there twice",
				"Two entries hold the same key with another comment or other spaces. Keep one of them.")
		}
		seen[identity] = true
	}
}

// sameSSHKeys compares two sets of key lines by the form that the API stores.
func sameSSHKeys(a, b types.Set) bool {
	if a.IsNull() || b.IsNull() {
		return a.IsNull() == b.IsNull()
	}
	left, right := sshKeyLines(a), sshKeyLines(b)
	return slices.Equal(left, right)
}

// sshKeyLines gives the clean lines of a set, in a fixed order.
func sshKeyLines(set types.Set) []string {
	var lines []string
	for _, element := range set.Elements() {
		if key, ok := element.(types.String); ok {
			lines = append(lines, cleanSSHKey(key.ValueString()))
		}
	}
	slices.Sort(lines)
	return lines
}

// keepSameSSHKeys plans no change when the keys in the configuration and in the
// state differ only in spaces or line breaks.
type keepSameSSHKeys struct{}

func (keepSameSSHKeys) Description(context.Context) string {
	return "Spaces and line breaks around a key are no change."
}

func (m keepSameSSHKeys) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (keepSameSSHKeys) PlanModifySet(_ context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if req.StateValue.IsNull() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	for _, element := range req.PlanValue.Elements() {
		if element.IsUnknown() {
			return
		}
	}
	if sameSSHKeys(req.StateValue, req.PlanValue) {
		resp.PlanValue = req.StateValue
	}
}
