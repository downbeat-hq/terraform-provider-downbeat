package provider

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Tests without a Downbeat and without Terraform: resourceTF makes the calls
// Terraform makes, against a stand-in for the API.

// resourceTF is Terraform's side for one resource.
type resourceTF struct {
	t       *testing.T
	srv     tfprotov6.ProviderServer
	name    string // e.g. downbeat_channel
	typ     tftypes.Object
	schema  []*tfprotov6.SchemaAttribute
	sources map[string]*tfprotov6.Schema
	state   tftypes.Value
}

func newResourceTF(t *testing.T, name string, api http.Handler) *resourceTF {
	t.Helper()
	hs := httptest.NewServer(api)
	t.Cleanup(hs.Close)
	srv, err := protoV6Factories["downbeat"]()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	schemas, err := srv.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	schema := schemas.ResourceSchemas[name]
	c := &resourceTF{t: t, srv: srv, name: name, typ: schema.ValueType().(tftypes.Object),
		schema: schema.Block.Attributes, sources: schemas.DataSourceSchemas}
	c.state = tftypes.NewValue(c.typ, nil)
	conf := tftypes.NewValue(schemas.Provider.ValueType(), map[string]tftypes.Value{
		"base_url": tftypes.NewValue(tftypes.String, hs.URL),
		"api_key":  tftypes.NewValue(tftypes.String, "dbk_test"),
	})
	resp, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: c.encode(conf)})
	c.ok(err, resp.Diagnostics)
	return c
}

func (c *resourceTF) ok(err error, diags []*tfprotov6.Diagnostic) {
	c.t.Helper()
	if err != nil {
		c.t.Fatal(err)
	}
	if p := problems(diags); p != "" {
		c.t.Fatal(p)
	}
}

func problems(diags []*tfprotov6.Diagnostic) string {
	var out []string
	for _, d := range diags {
		out = append(out, d.Summary+": "+d.Detail)
	}
	return strings.Join(out, "\n")
}

func (c *resourceTF) encode(v tftypes.Value) *tfprotov6.DynamicValue {
	c.t.Helper()
	dv, err := tfprotov6.NewDynamicValue(v.Type(), v)
	if err != nil {
		c.t.Fatal(err)
	}
	return &dv
}

func (c *resourceTF) decode(dv *tfprotov6.DynamicValue) tftypes.Value {
	c.t.Helper()
	v, err := dv.Unmarshal(c.typ)
	if err != nil {
		c.t.Fatal(err)
	}
	return v
}

func (c *resourceTF) attrs(v tftypes.Value) map[string]tftypes.Value {
	c.t.Helper()
	m := map[string]tftypes.Value{}
	if err := v.As(&m); err != nil {
		c.t.Fatal(err)
	}
	return m
}

// tfValue is v as a value of typ. Objects are given as maps, where an
// attribute left out is null, and lists and sets as slices.
func tfValue(typ tftypes.Type, v any) tftypes.Value {
	if v == nil {
		return tftypes.NewValue(typ, nil)
	}
	elems := func(elem tftypes.Type) []tftypes.Value {
		out := []tftypes.Value{}
		for _, e := range v.([]any) {
			out = append(out, tfValue(elem, e))
		}
		return out
	}
	switch typ := typ.(type) {
	case tftypes.Object:
		vals := map[string]tftypes.Value{}
		for name, at := range typ.AttributeTypes {
			vals[name] = tfValue(at, v.(map[string]any)[name])
		}
		return tftypes.NewValue(typ, vals)
	case tftypes.List:
		return tftypes.NewValue(typ, elems(typ.ElementType))
	case tftypes.Set:
		return tftypes.NewValue(typ, elems(typ.ElementType))
	}
	return tftypes.NewValue(typ, v)
}

// is reports whether an attribute of the state has this value (see tfValue).
func (c *resourceTF) is(name string, want any) bool {
	c.t.Helper()
	return c.attrs(c.state)[name].Equal(tfValue(c.typ.AttributeTypes[name], want))
}

// want fails unless the state has these values.
func (c *resourceTF) want(what string, want map[string]any) {
	c.t.Helper()
	for name, v := range want {
		if !c.is(name, v) {
			c.t.Fatalf("%s: %s is %s, want %v", what, name, c.attrs(c.state)[name], v)
		}
	}
}

// refresh reads the resource into the state, which is null after it when the
// resource is gone.
func (c *resourceTF) refresh() {
	c.t.Helper()
	resp, err := c.srv.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: c.name, CurrentState: c.encode(c.state)})
	c.ok(err, resp.Diagnostics)
	c.state = c.decode(resp.NewState)
}

// proposed is the new state that Terraform proposes to the provider: the
// configuration, and for what it leaves out the value that the state has, if
// the attribute is computed. (objchange.ProposedNew in Terraform.)
func (c *resourceTF) proposed(schema []*tfprotov6.SchemaAttribute, state, config tftypes.Value) tftypes.Value {
	c.t.Helper()
	had, out := map[string]tftypes.Value{}, c.attrs(config)
	if !state.IsNull() {
		had = c.attrs(state)
	}
	for _, a := range schema {
		old, ok := had[a.Name]
		if !ok {
			old = tftypes.NewValue(a.ValueType(), nil)
		}
		switch {
		case out[a.Name].IsNull() && a.Computed && !c.configuredOnly(a, old):
			out[a.Name] = old
		case out[a.Name].IsNull() || a.NestedType == nil:
		case a.NestedType.Nesting == tfprotov6.SchemaObjectNestingModeSingle:
			out[a.Name] = c.proposed(a.NestedType.Attributes, old, out[a.Name])
		}
	}
	return tftypes.NewValue(config.Type(), out)
}

// configuredOnly reports whether v has a value inside that only a
// configuration can have set: Terraform then takes the attribute as removed
// from the configuration, and does not propose the old value.
func (c *resourceTF) configuredOnly(a *tfprotov6.SchemaAttribute, v tftypes.Value) bool {
	if a.NestedType == nil || a.NestedType.Nesting != tfprotov6.SchemaObjectNestingModeSingle || v.IsNull() {
		return false
	}
	vals := c.attrs(v)
	return slices.ContainsFunc(a.NestedType.Attributes, func(in *tfprotov6.SchemaAttribute) bool {
		return in.Optional && !in.Computed && !vals[in.Name].IsNull()
	})
}

// plan plans the configuration given by set.
func (c *resourceTF) plan(set map[string]any) (*tfprotov6.PlanResourceChangeResponse, *tfprotov6.DynamicValue) {
	c.t.Helper()
	config := tfValue(c.typ, set)
	conf := c.encode(config)
	valid, err := c.srv.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: c.name, Config: conf})
	c.ok(err, valid.Diagnostics)
	plan, err := c.srv.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{TypeName: c.name,
		PriorState: c.encode(c.state), ProposedNewState: c.encode(c.proposed(c.schema, c.state, config)), Config: conf})
	c.ok(err, plan.Diagnostics)
	return plan, conf
}

// invalid is why the configuration is refused before anything is planned.
func (c *resourceTF) invalid(set map[string]any) string {
	c.t.Helper()
	valid, err := c.srv.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: c.name, Config: c.encode(tfValue(c.typ, set))})
	if err != nil {
		c.t.Fatal(err)
	}
	return problems(valid.Diagnostics)
}

// apply plans the configuration given by set and applies it if it changes
// something, which it reports. Like Terraform, it fails when the resource
// would be replaced and when the result is not what was planned.
func (c *resourceTF) apply(set map[string]any) (changed bool) {
	c.t.Helper()
	changed, problem := c.try(set)
	if problem != "" {
		c.t.Fatal(problem)
	}
	return changed
}

// try is apply for a change that the API may refuse.
func (c *resourceTF) try(set map[string]any) (changed bool, problem string) {
	c.t.Helper()
	plan, conf := c.plan(set)
	if !c.state.IsNull() && len(plan.RequiresReplace) > 0 {
		c.t.Fatalf("would replace it: %v", plan.RequiresReplace)
	}
	planned := c.decode(plan.PlannedState)
	if planned.Equal(c.state) {
		return false, ""
	}
	done, err := c.srv.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{TypeName: c.name,
		PriorState: c.encode(c.state), PlannedState: plan.PlannedState, Config: conf, PlannedPrivate: plan.PlannedPrivate})
	if err != nil {
		c.t.Fatal(err)
	}
	before := c.state
	c.state = c.decode(done.NewState)
	if p := problems(done.Diagnostics); p != "" {
		if c.state.IsNull() {
			c.state = before // Terraform does not let a change that fails remove it
		}
		return true, p
	}
	after := c.attrs(c.state)
	for name, v := range c.attrs(planned) {
		if v.IsFullyKnown() && !v.Equal(after[name]) {
			c.t.Fatalf("%s: planned %s, got %s", name, v, after[name])
		}
		if !after[name].IsFullyKnown() {
			c.t.Fatalf("%s is unknown after the apply", name)
		}
	}
	return true, ""
}

// destroy returns why it could not.
func (c *resourceTF) destroy() (problem string) {
	c.t.Helper()
	gone := c.encode(tftypes.NewValue(c.typ, nil))
	done, err := c.srv.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{TypeName: c.name,
		PriorState: c.encode(c.state), PlannedState: gone, Config: gone})
	if err != nil {
		c.t.Fatal(err)
	}
	c.state = c.decode(done.NewState)
	return problems(done.Diagnostics)
}

// importID imports and reads, and returns why it could not. The state is null
// when there is nothing under the id.
func (c *resourceTF) importID(id string) (problem string) {
	c.t.Helper()
	resp, err := c.srv.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: c.name, ID: id})
	if err != nil {
		c.t.Fatal(err)
	}
	if p := problems(resp.Diagnostics); p != "" {
		return p
	}
	c.state = c.decode(resp.ImportedResources[0].State)
	c.refresh()
	return ""
}

// upgrade loads a state that an earlier version of the provider wrote.
func (c *resourceTF) upgrade(raw string) {
	c.t.Helper()
	resp, err := c.srv.UpgradeResourceState(context.Background(), &tfprotov6.UpgradeResourceStateRequest{
		TypeName: c.name, RawState: &tfprotov6.RawState{JSON: []byte(raw)}})
	c.ok(err, resp.Diagnostics)
	c.state = c.decode(resp.UpgradedState)
}

// read reads a data source, and returns why it could not.
func (c *resourceTF) read(name string, set map[string]any) (got tftypes.Value, problem string) {
	c.t.Helper()
	typ := c.sources[name].ValueType()
	resp, err := c.srv.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: name, Config: c.encode(tfValue(typ, set))})
	if err != nil {
		c.t.Fatal(err)
	}
	if p := problems(resp.Diagnostics); p != "" {
		return got, p
	}
	if got, err = resp.State.Unmarshal(typ); err != nil {
		c.t.Fatal(err)
	}
	return got, ""
}

// fakeObjects stands in for a collection of the API, such as
// /api/v1/status-pages: it stores what is posted and merges what is patched.
type fakeObjects struct {
	path   string               // of the collection
	list   string               // the list's field in the answer
	id     string               // what the next new object gets
	made   func(map[string]any) // fills in what the API adds, on every write
	all    map[string]map[string]any
	writes []string // method, and the body of a POST or PATCH
}

func (f *fakeObjects) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	answer := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if f.all == nil {
		f.all = map[string]map[string]any{}
	}
	id, one := strings.CutPrefix(r.URL.Path, f.path+"/")
	o, found := f.all[id]
	if one && !found || !one && r.URL.Path != f.path {
		answer(http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if r.Method != http.MethodGet {
		body, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, strings.TrimSpace(r.Method+" "+string(body)))
		if r.Method == http.MethodDelete {
			delete(f.all, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost {
			o = map[string]any{"id": f.id, "created_at": "2027-01-10T03:00:00Z"}
			f.all[f.id] = o
		}
		if err := json.Unmarshal(body, &o); err != nil {
			answer(http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		f.made(o)
		answer(http.StatusOK, o)
		return
	}
	if one {
		answer(http.StatusOK, o)
		return
	}
	answer(http.StatusOK, map[string]any{f.list: slices.Collect(maps.Values(f.all))})
}

// sent fails unless these are the writes since the last call.
func (f *fakeObjects) sent(t *testing.T, what string, want ...string) {
	t.Helper()
	if !slices.Equal(f.writes, want) {
		t.Fatalf("%s: sent %q, want %q", what, f.writes, want)
	}
	f.writes = nil
}
