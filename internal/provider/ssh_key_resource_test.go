package provider

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/HiveNetCode/terraform-provider-hivenet/internal/acctest"
	"github.com/HiveNetCode/terraform-provider-hivenet/internal/client"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

type fakeSSHKey struct {
	id, name, content string
	deleted           bool
}

// fakeSSHKeyAPI trims the content and refuses a key already registered, as
// machines-api does.
type fakeSSHKeyAPI struct {
	mu      sync.Mutex
	keys    map[string]*fakeSSHKey
	creates int
}

func newFakeSSHKeyAPI(t *testing.T) (*fakeSSHKeyAPI, string) {
	t.Helper()
	f := &fakeSSHKeyAPI{keys: map[string]*fakeSSHKey{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv.URL + "/v1"
}

func (f *fakeSSHKeyAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	notFound := func() {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"Not found.","request_id":"r"}}`))
	}

	if r.URL.Path == "/v1/ssh-keys" && r.Method == http.MethodPost {
		var body struct{ Content, Name string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		content := strings.TrimSpace(body.Content)
		for _, k := range f.keys {
			if !k.deleted && sshKeyIdentity(k.content) == sshKeyIdentity(content) {
				w.WriteHeader(http.StatusConflict)
				_, _ = fmt.Fprintf(w, `{"error":{"code":"CONFLICT","message":"An SSH key with this fingerprint is already registered: %s.","request_id":"r"}}`, k.id)
				return
			}
		}
		f.creates++
		k := f.add(fmt.Sprintf("bbbbbbbb-0000-0000-0000-%012d", f.creates), strings.TrimSpace(body.Name), content)
		w.WriteHeader(http.StatusCreated)
		f.write(w, k)
		return
	}

	id, ok := strings.CutPrefix(r.URL.Path, "/v1/ssh-keys/")
	k := f.keys[id]
	switch {
	case !ok || k == nil:
		notFound()
	case r.Method == http.MethodDelete:
		k.deleted = true
		w.WriteHeader(http.StatusNoContent)
	case k.deleted:
		notFound()
	default:
		f.write(w, k)
	}
}

func (f *fakeSSHKeyAPI) add(id, name, content string) *fakeSSHKey {
	k := &fakeSSHKey{id: id, name: name, content: content}
	f.keys[id] = k
	return k
}

func (f *fakeSSHKeyAPI) write(w http.ResponseWriter, k *fakeSSHKey) {
	var name any
	if k.name != "" {
		name = k.name
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": k.id, "name": name, "fingerprint": "SHA256:fake-" + k.id[len(k.id)-4:],
		"content": k.content, "created_at": "2026-12-01T10:00:00.000Z",
	})
}

func (f *fakeSSHKeyAPI) live() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, k := range f.keys {
		if !k.deleted {
			n++
		}
	}
	return n
}

// testPublicKey returns a fresh OpenSSH ed25519 public key line.
func testPublicKey(t *testing.T, comment string) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var blob []byte
	for _, part := range [][]byte{[]byte("ssh-ed25519"), pub} {
		blob = binary.BigEndian.AppendUint32(blob, uint32(len(part)))
		blob = append(blob, part...)
	}
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + " " + comment
}

func sshKeyConfig(content, name string) string {
	nameLine := ""
	if name != "" {
		nameLine = fmt.Sprintf("  name    = %q\n", name)
	}
	return fmt.Sprintf(`
resource "hivenet_ssh_key" "k" {
  content = %q
%s}
`, content, nameLine)
}

func TestSSHKeyResource_lifecycle(t *testing.T) {
	f, endpoint := newFakeSSHKeyAPI(t)
	// As file() reads it: the fake trims the trailing newline.
	key := testPublicKey(t, "me@laptop") + "\n"
	newComment := strings.Replace(key, "me@laptop", "me@desktop", 1)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if n := f.live(); n != 0 {
				return fmt.Errorf("%d keys left after destroy", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: fakeProviderConfig(endpoint) + sshKeyConfig(key, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hivenet_ssh_key.k", "id", "bbbbbbbb-0000-0000-0000-000000000001"),
					resource.TestCheckResourceAttr("hivenet_ssh_key.k", "content", key),
					resource.TestCheckNoResourceAttr("hivenet_ssh_key.k", "name"),
					resource.TestCheckResourceAttr("hivenet_ssh_key.k", "fingerprint", "SHA256:fake-0001"),
					resource.TestCheckResourceAttr("hivenet_ssh_key.k", "created_at", "2026-12-01T10:00:00.000Z"),
				),
			},
			{
				ResourceName:      "hivenet_ssh_key.k",
				ImportState:       true,
				ImportStateVerify: true,
				// Import reads the key as the API stores it.
				ImportStateVerifyIgnore: []string{"content"},
			},
			{
				Config: fakeProviderConfig(endpoint) + sshKeyConfig(newComment, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("hivenet_ssh_key.k", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hivenet_ssh_key.k", "id", "bbbbbbbb-0000-0000-0000-000000000001"),
					resource.TestCheckResourceAttr("hivenet_ssh_key.k", "content", newComment),
				),
			},
			{
				Config: fakeProviderConfig(endpoint) + sshKeyConfig(newComment, "my laptop"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("hivenet_ssh_key.k", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("hivenet_ssh_key.k", "name", "my laptop"),
			},
			{
				Config: fakeProviderConfig(endpoint) + sshKeyConfig(testPublicKey(t, "me@laptop"), "my laptop"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("hivenet_ssh_key.k", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
			},
		},
	})
}

func TestSSHKeyResource_alreadyRegistered(t *testing.T) {
	f, endpoint := newFakeSSHKeyAPI(t)
	key := testPublicKey(t, "me@laptop")
	f.add("cccccccc-0000-0000-0000-000000000001", "console", key)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fakeProviderConfig(endpoint) + sshKeyConfig(key, ""),
			ExpectError: regexp.MustCompile(`(?s)already registered on the account as\s+cccccccc-0000-0000-0000-000000000001` +
				`.*import \{\n\s*to = <this resource>\n\s*id = "cccccccc-0000-0000-0000-000000000001"\n\s*\}`),
		}},
	})
}

// TestSSHKeyResource_multipleLines checks that a second key is refused, also
// when appended to a registered one, where no API call would catch it.
func TestSSHKeyResource_multipleLines(t *testing.T) {
	_, endpoint := newFakeSSHKeyAPI(t)
	key := testPublicKey(t, "me@laptop")
	twoKeys := key + "\n" + testPublicKey(t, "me@desktop") + "\n"
	singleLine := regexp.MustCompile(`must be a single public key line`)
	padded := fakeProviderConfig(endpoint) + sshKeyConfig("\n"+key+"\n\n", "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      fakeProviderConfig(endpoint) + sshKeyConfig(twoKeys, ""),
				ExpectError: singleLine,
			},
			{Config: padded},
			{
				Config:      fakeProviderConfig(endpoint) + sshKeyConfig(twoKeys, ""),
				ExpectError: singleLine,
			},
			// Destroy runs with the last config, so it must be valid.
			{Config: padded, PlanOnly: true},
		},
	})
}

func TestSSHKeyResource_deletedOutsideTerraform(t *testing.T) {
	f, endpoint := newFakeSSHKeyAPI(t)
	key := testPublicKey(t, "me@laptop")
	config := fakeProviderConfig(endpoint) + sshKeyConfig(key, "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, k := range f.keys {
						k.deleted = true
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("hivenet_ssh_key.k", plancheck.ResourceActionCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("hivenet_ssh_key.k", "id", "bbbbbbbb-0000-0000-0000-000000000002"),
			},
		},
	})
}

// TestSSHKeyResource_importThenPlan imports a key registered elsewhere and
// applies a config that reads it with file(): only state changes.
func TestSSHKeyResource_importThenPlan(t *testing.T) {
	f, endpoint := newFakeSSHKeyAPI(t)
	key := testPublicKey(t, "me@laptop")
	f.add("cccccccc-0000-0000-0000-000000000001", "", key)
	config := fakeProviderConfig(endpoint) + sshKeyConfig(key+"\n", "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "hivenet_ssh_key.k",
				ImportState:        true,
				ImportStateId:      "cccccccc-0000-0000-0000-000000000001",
				ImportStatePersist: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("hivenet_ssh_key.k", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr("hivenet_ssh_key.k", "id", "cccccccc-0000-0000-0000-000000000001"),
			},
		},
	})
	if f.creates != 0 {
		t.Errorf("%d keys registered, want 0", f.creates)
	}
}

func TestSSHKeyResource_invalidName(t *testing.T) {
	_, endpoint := newFakeSSHKeyAPI(t)

	for _, name := range []string{" laptop", "laptop\n", "\u00a0laptop", "laptop\u3000", "\ufefflaptop", "lap\ttop"} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      fakeProviderConfig(endpoint) + sshKeyConfig(testPublicKey(t, "x"), name),
					ExpectError: regexp.MustCompile(`must not start or end with whitespace`),
				}},
			})
		})
	}
}

func TestSSHKeyNamePattern(t *testing.T) {
	for _, name := range []string{"a", "my laptop", "ноутбук Андрія", "work 🔑"} {
		if !sshKeyNamePattern.MatchString(name) {
			t.Errorf("%q refused", name)
		}
	}
}

func TestSSHKeyIdentity(t *testing.T) {
	for in, want := range map[string]string{
		"ssh-ed25519 AAAA me@laptop\n": "ssh-ed25519 AAAA",
		"ssh-ed25519 AAAA":             "ssh-ed25519 AAAA",
		"  ssh-rsa  BBBB  a b c ":      "ssh-rsa BBBB",
		"garbage\n":                    "garbage",
	} {
		if got := sshKeyIdentity(in); got != want {
			t.Errorf("sshKeyIdentity(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAccSSHKeyResource registers a fresh key, imports it, and checks that
// registering the same key again is refused with its ID.
func TestAccSSHKeyResource(t *testing.T) {
	key := testPublicKey(t, "tf-acc")
	name := acctest.NamePrefix + "ssh-key"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckSSHKeysDeleted,
		Steps: []resource.TestStep{
			{
				Config: sshKeyConfig(key, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("hivenet_ssh_key.k", "id"),
					resource.TestCheckResourceAttr("hivenet_ssh_key.k", "name", name),
					resource.TestMatchResourceAttr("hivenet_ssh_key.k", "fingerprint", regexp.MustCompile(`^SHA256:`)),
					resource.TestCheckResourceAttrSet("hivenet_ssh_key.k", "created_at"),
				),
			},
			{
				ResourceName:      "hivenet_ssh_key.k",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: sshKeyConfig(key, name) + `
resource "hivenet_ssh_key" "again" {
  content = hivenet_ssh_key.k.content
}
`,
				ExpectError: regexp.MustCompile(`already registered on the account as`),
			},
		},
	})
}

func testAccCheckSSHKeysDeleted(s *terraform.State) error {
	c, err := acctest.Client()
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "hivenet_ssh_key" {
			continue
		}
		_, err := c.GetSSHKey(context.Background(), rs.Primary.ID)
		if err == nil {
			return fmt.Errorf("SSH key %s still exists", rs.Primary.ID)
		}
		if !client.IsStatus(err, http.StatusNotFound) {
			return err
		}
	}
	return nil
}
