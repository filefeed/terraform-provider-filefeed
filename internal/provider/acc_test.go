package provider

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"golang.org/x/crypto/ssh"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
	"github.com/filefeed/terraform-provider-filefeed/internal/standin"
)

// The acceptance tests run a real terraform or tofu through plan, apply, import
// and destroy. They talk to the stand-in, or to a local backend when these
// variables are set. They never talk to another machine.
const (
	envAccBaseURL = "FILEFEED_ACC_BASE_URL"
	envAccAPIKey  = "FILEFEED_ACC_API_KEY"
	envAccSFTP    = "FILEFEED_ACC_SFTP_ADDRESS"

	// Keys of an admin of another workspace, and of a client_admin of the first
	// one who may see no connection. Without them their test is skipped.
	envAccOtherAPIKey  = "FILEFEED_ACC_OTHER_API_KEY"
	envAccScopedAPIKey = "FILEFEED_ACC_SCOPED_API_KEY"
)

// backend is where one test runs. The field standin is nil on a real backend.
type backend struct {
	url, key            string
	otherKey, scopedKey string
	standin             *standin.Server
	api                 *client.Client
}

func newBackend(t *testing.T) *backend {
	t.Helper()
	b := &backend{}
	if base := os.Getenv(envAccBaseURL); base != "" {
		parsed, err := url.Parse(base)
		if err != nil || (parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "localhost") {
			t.Fatalf("%s must be a backend on this machine: these tests create and delete", envAccBaseURL)
		}
		b.url, b.key = base, os.Getenv(envAccAPIKey)
		b.otherKey, b.scopedKey = os.Getenv(envAccOtherAPIKey), os.Getenv(envAccScopedAPIKey)
	} else {
		b.standin = standin.New()
		t.Cleanup(b.standin.Close)
		b.url, b.key = b.standin.URL, standin.APIKey
		b.otherKey, b.scopedKey = standin.OtherAPIKey, standin.ScopedAPIKey
	}
	api, err := client.New(b.url, b.key, "acceptance-test")
	if err != nil {
		t.Fatal(err)
	}
	b.api = api
	return b
}

// needsStandin skips a test that changes things behind the back of Terraform in
// a way that only the stand-in can do.
func needsStandin(t *testing.T) *backend {
	t.Helper()
	b := newBackend(t)
	if b.standin == nil {
		t.Skip("this test needs the stand-in")
	}
	return b
}

func (b *backend) config(body string) string {
	return fmt.Sprintf("provider \"filefeed\" {\n  base_url = %q\n  api_key  = %q\n}\n", b.url, b.key) + body
}

func factories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"filefeed": providerserver.NewProtocol6WithError(New("test")()),
	}
}

// writeOnlyChecks skips a test on a CLI that has no write-only attributes.
func writeOnlyChecks() []tfversion.TerraformVersionCheck {
	return []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)}
}

// accName is a name that no other run uses: a folder of a deleted connection
// stays in the bucket, and a second one of that name gets another user name.
func accName(what string) string {
	raw := make([]byte, 4)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	return "tfacc " + what + " " + hex.EncodeToString(raw)
}

type keyPair struct {
	public string
	signer ssh.Signer
}

func newKey(t *testing.T, comment string) keyPair {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if comment != "" {
		line += " " + comment
	}
	return keyPair{line, signer}
}

// signIn tries a real SFTP sign-in, when the run names an SFTP server.
func signIn(t *testing.T, user string, auth ssh.AuthMethod, want bool) {
	t.Helper()
	address := os.Getenv(envAccSFTP)
	if address == "" {
		return
	}
	connection, err := ssh.Dial("tcp", address, &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{auth}, Timeout: 20 * time.Second,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // a container on this machine
	})
	if err == nil {
		_ = connection.Close()
	}
	if (err == nil) != want {
		t.Errorf("sign-in of %s: got error %v, want success %v", user, err, want)
	} else {
		t.Logf("sign-in of %s: success %v, as expected", user, want)
	}
}

// attribute reads one value of the state after a step.
func attribute(name, key string, into *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		found, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s is not in the state", name)
		}
		*into = found.Primary.Attributes[key]
		if *into == "" {
			return fmt.Errorf("%s.%s is empty", name, key)
		}
		return nil
	}
}

// notInState fails when a text is anywhere in the state.
func notInState(secret string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if strings.Contains(s.String(), secret) {
			return errors.New("a write-only value is in the state")
		}
		return nil
	}
}

// destroyed checks in the API that the connections of a test are gone.
func (b *backend) destroyed(names ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		connections, err := b.api.ListConnections(context.Background())
		if err != nil {
			return err
		}
		for _, connection := range connections {
			for _, name := range names {
				if connection.Name == name {
					return fmt.Errorf("the connection %q is still there", name)
				}
			}
		}
		return nil
	}
}

func match(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }
