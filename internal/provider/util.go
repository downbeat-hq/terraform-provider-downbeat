package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

// configuredClient takes the client from provider data in Configure.
func configuredClient(data any, diags *diag.Diagnostics) *client.Client {
	if data == nil {
		return nil // provider not configured yet (validation)
	}
	c, ok := data.(*client.Client)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T", data))
		return nil
	}
	return c
}

// resourceClient and dataSourceClient adapt configuredClient.
func resourceClient(req resource.ConfigureRequest, resp *resource.ConfigureResponse) *client.Client {
	return configuredClient(req.ProviderData, &resp.Diagnostics)
}

func dataSourceClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *client.Client {
	return configuredClient(req.ProviderData, &resp.Diagnostics)
}

func timeString(t time.Time) types.String {
	if t.IsZero() {
		return types.StringNull()
	}
	return types.StringValue(t.UTC().Format(time.RFC3339))
}

func timePtrString(t *time.Time) types.String {
	if t == nil {
		return types.StringNull()
	}
	return timeString(*t)
}

func stringSet(ctx context.Context, in []string, diags *diag.Diagnostics) types.Set {
	if in == nil {
		in = []string{}
	}
	s, d := types.SetValueFrom(ctx, types.StringType, in)
	diags.Append(d...)
	return s
}

func int64Set(ctx context.Context, in []int64, diags *diag.Diagnostics) types.Set {
	if in == nil {
		in = []int64{}
	}
	s, d := types.SetValueFrom(ctx, types.Int64Type, in)
	diags.Append(d...)
	return s
}

func emptySet(t attr.Type) types.Set {
	return types.SetValueMust(t, []attr.Value{})
}

// trimmed refuses empty text and spaces around it, which Downbeat would drop:
// what it keeps would then not be what was planned.
func trimmed() validator.String {
	return stringvalidator.RegexMatches(regexp.MustCompile(`^\S(?:(?s:.*)\S)?$`), "must not be empty, or start or end with a space")
}

// plainEmail refuses what is not an address alone, such as one with a name.
func plainEmail() validator.String {
	return stringvalidator.RegexMatches(regexp.MustCompile(`^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$`), "must be a plain email address, e.g. sam@example.com")
}

// sameEmail compares addresses as Downbeat does.
func sameEmail(a, b string) bool {
	return strings.ToLower(strings.TrimSpace(a)) == strings.ToLower(strings.TrimSpace(b))
}

// otherEmailReplaces replaces the resource when its address becomes another
// one, and not when only upper and lower case change.
func otherEmailReplaces() planmodifier.String {
	const what = "Another address replaces the resource."
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !sameEmail(req.StateValue.ValueString(), req.PlanValue.ValueString())
		}, what, what)
}

func apiError(diags *diag.Diagnostics, what string, err error) {
	diags.AddError("Downbeat: could not "+what, err.Error())
}

type (
	attrType  = attr.Type
	attrValue = attr.Value
)

func asAPIError(err error, target **client.Error) bool { return errors.As(err, target) }
