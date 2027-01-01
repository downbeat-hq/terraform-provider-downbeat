package provider

import (
	"context"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*accountResource)(nil)
	_ resource.ResourceWithImportState = (*accountResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*accountResource)(nil)
)

func newAccountResource() resource.Resource { return &accountResource{} }

// accountResource is the account that the provider's key belongs to. It is
// always there: Terraform neither makes it nor deletes it.
type accountResource struct{ client *client.Client }

type accountModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *accountResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_account"
}

func (r *accountResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The settings of the account that the provider's API key belongs to. Needs an `admin` key; a key with a lower role can read them, but not change them.\n\n" +
			"The account is there already, so this makes no new one: creating the resource renames the account. " +
			"Use one for each account, as two would rename it back and forth. To manage several accounts, give each its own `provider` block with an `alias`.\n\n" +
			"~> If you give the provider a key of another account, that account's name looks like drift, and the next apply renames that account. " +
			"Before you manage an account, import it by its present name: that fails with a key of another account, and the plan then shows the old name.\n\n" +
			"Destroying the resource changes nothing: the account stays, with the name it has.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "The account's name: one line of 1 to 100 characters. It tells people with several accounts which one they are in, " +
					"and it is in the emails that invite someone or ask to confirm an alert address.",
				Validators: append([]validator.String{stringvalidator.UTF8LengthBetween(1, 100), trimmed()}, asKept()...),
			},
		},
	}
}

func (r *accountResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = resourceClient(req, resp)
}

// asKept refuses what Downbeat would change in an account's name, or refuse, so
// that the name it keeps is the one that was planned.
func asKept() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(regexp.MustCompile(`^(?:[^\s\v\x{85}\p{Z}]| )*$`),
			"must be one line, without tabs or spaces other than the plain one (a pasted name can hold a no-break space)"),
		stringvalidator.RegexMatches(regexp.MustCompile(`^(?:[^\x{200C}\x{200D}](?:(?s:.*)[^\x{200C}\x{200D}])?)?$`),
			"must not start or end with an invisible joiner (U+200C or U+200D)"),
	}
}

// ModifyPlan says what destroying does not do.
func (r *accountResource) ModifyPlan(_ context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		resp.Diagnostics.AddWarning("The Downbeat account stays",
			"Destroying downbeat_account only takes it out of the Terraform state. The account is not deleted, and keeps the name it has.")
	}
}

// rename returns the name that the account has after it, or "" when that is
// the one from before. It adds an error unless that is the name asked for.
func (r *accountResource) rename(ctx context.Context, name string, diags *diag.Diagnostics) (kept string) {
	a, err := r.client.UpdateAccount(ctx, name)
	if err != nil {
		apiError(diags, "rename the account", err)
		return ""
	}
	if a.Name != name {
		diags.AddAttributeError(path.Root("name"), "Downbeat keeps another name",
			fmt.Sprintf("The account is now called %q, not %q. Write the name as Downbeat keeps it.", a.Name, name))
	}
	return a.Name
}

func (r *accountResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan accountModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.rename(ctx, plan.Name.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *accountResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	me, err := r.client.Me(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "read the account", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, accountModel{Name: types.StringValue(me.Account)})...)
}

func (r *accountResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan accountModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Also after an error: the account may have another name than before.
	if kept := r.rename(ctx, plan.Name.ValueString(), &resp.Diagnostics); kept != "" {
		resp.Diagnostics.Append(resp.State.Set(ctx, accountModel{Name: types.StringValue(kept)})...)
	}
}

// Delete leaves the account alone: see ModifyPlan.
func (r *accountResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

// ImportState takes the account's present name. A key has one account, so the
// name chooses nothing: it makes sure that the key is for the account meant.
func (r *accountResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	me, err := r.client.Me(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "read the account", err)
		return
	}
	if req.ID != me.Account {
		resp.Diagnostics.AddError("Another account",
			fmt.Sprintf("The account of this API key is called %q, not %q. Import it by the name it has now, or give the provider a key of the account you mean.", me.Account, req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), me.Account)...)
}
