package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/HiveNetCode/terraform-provider-hivenet/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure   = &sshKeyResource{}
	_ resource.ResourceWithImportState = &sshKeyResource{}

	// The API trims Unicode spaces and U+FEFF from the name, so padding would
	// never read back as written, and refuses control characters anywhere.
	sshKeyNamePattern = regexp.MustCompile(`^[^\p{Z}\p{Cc}\x{FEFF}]([^\p{Cc}]*[^\p{Z}\p{Cc}\x{FEFF}])?$`)
	// Blank lines around the key are fine: the API trims them.
	sshKeySingleLine = regexp.MustCompile(`^\s*[^\r\n]*\S[^\r\n]*\s*$`)
	uuidInText       = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
)

func NewSSHKeyResource() resource.Resource {
	return &sshKeyResource{}
}

type sshKeyResource struct {
	client *client.Client
}

type sshKeyResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Content     types.String `tfsdk:"content"`
	Fingerprint types.String `tfsdk:"fingerprint"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *sshKeyResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (r *sshKeyResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Registers an SSH public key on the account. Changing the key or its name replaces it.\n\n" +
			"A new instance gets the key registered **most recently** at the moment it is created; `hivenet_instance` " +
			"has no argument to pick one. Give the instance `depends_on = [hivenet_ssh_key.<name>]` so the key exists first, " +
			"and avoid registering other keys while instances are being created. Deleting a key does not remove it from " +
			"instances that already have it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Key ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"content": schema.StringAttribute{
				MarkdownDescription: "One OpenSSH public key line, e.g. `file(\"~/.ssh/id_ed25519.pub\")`. Ed25519, ECDSA, " +
					"the `sk-` security-key types and RSA of 2048 bits or more are accepted. Changing the key type or key data " +
					"replaces the key; changing only the comment or surrounding whitespace is saved to state without calling " +
					"the API. A key already registered on the account is refused; import it instead.",
				Required: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 8192),
					stringvalidator.RegexMatches(sshKeySingleLine, "must be a single public key line"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
					func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = req.PlanValue.IsUnknown() ||
							sshKeyIdentity(req.PlanValue.ValueString()) != sshKeyIdentity(req.StateValue.ValueString())
					},
					"Replaces the key when its type or data changes.",
					"Replaces the key when its type or data changes.",
				)},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Label for the key, up to 100 characters.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.UTF8LengthBetween(1, 100),
					stringvalidator.RegexMatches(sshKeyNamePattern,
						"must not start or end with whitespace, or contain control characters"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"fingerprint": schema.StringAttribute{
				MarkdownDescription: "SHA256 fingerprint, as `ssh-keygen -lf` prints it.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the key was registered (RFC 3339).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *sshKeyResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *sshKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan sshKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key, err := r.client.CreateSSHKey(ctx, client.CreateSSHKeyRequest{
		Content: plan.Content.ValueString(),
		Name:    plan.Name.ValueString(),
	})
	switch {
	case client.IsStatus(err, http.StatusConflict):
		detail := "This key is already registered on the account. Import it instead of registering it again."
		if id := uuidInText.FindString(err.Error()); id != "" {
			detail = fmt.Sprintf("This key is already registered on the account as %s. Import it instead, e.g. with "+
				"this block:\n\nimport {\n  to = <this resource>\n  id = %q\n}", id, id)
		}
		resp.Diagnostics.AddError("Registering SSH key", err.Error()+"\n\n"+detail)
		return
	case err != nil && client.IsCreateOutcomeUnknown(err):
		resp.Diagnostics.AddError("Registering SSH key", err.Error()+"\n\nThe key may have been registered. "+
			"Apply again: if it was, the API refuses it with the existing key's ID, which you can import.")
		return
	case err != nil:
		resp.Diagnostics.AddError("Registering SSH key", err.Error())
		return
	}

	setFromSSHKey(&plan, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *sshKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state sshKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key, err := r.client.GetSSHKey(ctx, state.ID.ValueString())
	if client.IsStatus(err, http.StatusNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading SSH key", err.Error())
		return
	}

	setFromSSHKey(&state, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only runs for a content change that keeps the same key, which the
// API has nothing to store for.
func (r *sshKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan sshKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *sshKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state sshKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteSSHKey(ctx, state.ID.ValueString())
	if err != nil && !client.IsStatus(err, http.StatusNotFound) {
		resp.Diagnostics.AddError("Deleting SSH key", err.Error())
	}
}

func (r *sshKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// setFromSSHKey keeps the configured content when it is the same key, so the
// trailing newline the API trims is not read back as a change.
func setFromSSHKey(m *sshKeyResourceModel, key *client.SSHKey) {
	m.ID = types.StringValue(key.ID)
	m.Name = types.StringPointerValue(key.Name)
	m.Fingerprint = types.StringPointerValue(key.Fingerprint)
	m.CreatedAt = types.StringPointerValue(key.CreatedAt)
	if m.Content.IsNull() || m.Content.IsUnknown() || sshKeyIdentity(m.Content.ValueString()) != sshKeyIdentity(key.Content) {
		m.Content = types.StringValue(key.Content)
	}
}

// sshKeyIdentity is the key type and key data, without the comment.
func sshKeyIdentity(line string) string {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return strings.TrimSpace(line)
	}
	return fields[0] + " " + fields[1]
}
