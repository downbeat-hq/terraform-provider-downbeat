package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// These tests need no Downbeat and no Terraform: they make the calls
// Terraform makes, against a stand-in for the API with one channel.

type fakeChannelAPI struct {
	name    string
	details bool
	writes  []string // the POST and PATCH bodies it got
}

func (f *fakeChannelAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/channels/7":
	case "GET /api/v1/channels":
		_ = json.NewEncoder(w).Encode(map[string]any{"channels": []any{f.channel()}})
		return
	case "POST /api/v1/channels", "PATCH /api/v1/channels/7":
		body, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, string(body))
		var in struct {
			Name    *string `json:"name"`
			Details *bool   `json:"include_run_details"`
		}
		_ = json.Unmarshal(body, &in)
		if r.Method == http.MethodPatch && in.Name == nil && in.Details == nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		if in.Name != nil {
			f.name = *in.Name
		}
		if in.Details != nil {
			f.details = *in.Details
		}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(f.channel())
}

func (f *fakeChannelAPI) channel() map[string]any {
	return map[string]any{"id": 7, "kind": "ntfy", "name": f.name, "target": "ntfy.sh/…",
		"include_run_details": f.details, "last_error": nil, "checks": 0, "created_at": "2027-01-10T03:00:00Z"}
}

// channelTF is Terraform's side for one downbeat_channel.
type channelTF struct {
	t     *testing.T
	srv   tfprotov6.ProviderServer
	typ   tftypes.Object
	state tftypes.Value
}

func newChannelTF(t *testing.T, api http.Handler) *channelTF {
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
	c := &channelTF{t: t, srv: srv, typ: schemas.ResourceSchemas["downbeat_channel"].ValueType().(tftypes.Object)}
	c.state = tftypes.NewValue(c.typ, nil)
	conf := tftypes.NewValue(schemas.Provider.ValueType(), map[string]tftypes.Value{
		"base_url": tftypes.NewValue(tftypes.String, hs.URL),
		"api_key":  tftypes.NewValue(tftypes.String, "dbk_test"),
	})
	resp, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: c.encode(conf)})
	c.ok(err, resp.Diagnostics)
	return c
}

func (c *channelTF) ok(err error, diags []*tfprotov6.Diagnostic) {
	c.t.Helper()
	if err != nil {
		c.t.Fatal(err)
	}
	for _, d := range diags {
		c.t.Fatalf("%s: %s", d.Summary, d.Detail)
	}
}

func (c *channelTF) encode(v tftypes.Value) *tfprotov6.DynamicValue {
	c.t.Helper()
	dv, err := tfprotov6.NewDynamicValue(v.Type(), v)
	if err != nil {
		c.t.Fatal(err)
	}
	return &dv
}

func (c *channelTF) decode(dv *tfprotov6.DynamicValue) tftypes.Value {
	c.t.Helper()
	v, err := dv.Unmarshal(c.typ)
	if err != nil {
		c.t.Fatal(err)
	}
	return v
}

func (c *channelTF) attrs(v tftypes.Value) map[string]tftypes.Value {
	c.t.Helper()
	m := map[string]tftypes.Value{}
	if err := v.As(&m); err != nil {
		c.t.Fatal(err)
	}
	return m
}

// refresh reads the channel into the state.
func (c *channelTF) refresh() {
	c.t.Helper()
	resp, err := c.srv.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: "downbeat_channel", CurrentState: c.encode(c.state)})
	c.ok(err, resp.Diagnostics)
	c.state = c.decode(resp.NewState)
}

// apply plans the configuration given by set and applies it if it changes
// something, which it reports. Like Terraform, it fails when the channel would
// be replaced and when the result is not what was planned.
func (c *channelTF) apply(set map[string]any) (changed bool) {
	c.t.Helper()
	ctx := context.Background()
	computed := []string{"id", "name", "include_run_details", "target", "signing_secret", "created_at"}
	config, proposed := map[string]tftypes.Value{}, map[string]tftypes.Value{}
	for name, typ := range c.typ.AttributeTypes {
		config[name] = tftypes.NewValue(typ, set[name])
		proposed[name] = config[name]
		if set[name] != nil || !slices.Contains(computed, name) {
			continue
		}
		if c.state.IsNull() {
			proposed[name] = tftypes.NewValue(typ, tftypes.UnknownValue)
		} else {
			proposed[name] = c.attrs(c.state)[name]
		}
	}
	conf := c.encode(tftypes.NewValue(c.typ, config))
	plan, err := c.srv.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{TypeName: "downbeat_channel",
		PriorState: c.encode(c.state), ProposedNewState: c.encode(tftypes.NewValue(c.typ, proposed)), Config: conf})
	c.ok(err, plan.Diagnostics)
	if !c.state.IsNull() && len(plan.RequiresReplace) > 0 {
		c.t.Fatalf("would replace the channel: %v", plan.RequiresReplace)
	}
	planned := c.decode(plan.PlannedState)
	if planned.Equal(c.state) {
		return false
	}
	done, err := c.srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{TypeName: "downbeat_channel",
		PriorState: c.encode(c.state), PlannedState: plan.PlannedState, Config: conf, PlannedPrivate: plan.PlannedPrivate})
	c.ok(err, done.Diagnostics)
	c.state = c.decode(done.NewState)
	after := c.attrs(c.state)
	for name, v := range c.attrs(planned) {
		if v.IsKnown() && !v.Equal(after[name]) {
			c.t.Fatalf("%s: planned %s, got %s", name, v, after[name])
		}
	}
	return true
}

func (c *channelTF) details() bool {
	c.t.Helper()
	var b *bool
	if err := c.attrs(c.state)["include_run_details"].As(&b); err != nil {
		c.t.Fatal(err)
	}
	if b == nil {
		c.t.Fatal("include_run_details is null")
	}
	return *b
}

func ntfy(name string, details any) map[string]any {
	return map[string]any{"kind": "ntfy", "url": "https://ntfy.sh/x", "name": name, "include_run_details": details}
}

func TestChannelRunDetails(t *testing.T) {
	api := &fakeChannelAPI{}
	tf := newChannelTF(t, api)
	// Each step changes something outside, refreshes and applies.
	for i, s := range []struct {
		what    string
		outside func()
		config  map[string]any
		write   string // the body sent; none when the plan is empty
		want    bool
	}{
		{"left out of a new channel", nil, ntfy("a", nil), `{"kind":"ntfy","url":"https://ntfy.sh/x","name":"a"}`, false},
		{"unchanged", nil, ntfy("a", nil), "", false},
		{"switched on in the interface, not configured", func() { api.details = true }, ntfy("a", nil), "", true},
		{"a rename leaves it alone", nil, ntfy("b", nil), `{"name":"b"}`, true},
		{"on to off", nil, ntfy("b", false), `{"include_run_details":false}`, false},
		{"off to on, with a rename", nil, ntfy("c", true), `{"name":"c","include_run_details":true}`, true},
		{"drift is put back", func() { api.details = false }, ntfy("c", true), `{"include_run_details":true}`, true},
		{"taken out of the configuration", nil, ntfy("c", nil), "", true},
	} {
		if s.outside != nil {
			s.outside()
		}
		if i > 0 {
			tf.refresh()
		}
		api.writes = nil
		changed := tf.apply(s.config)
		var want []string
		if s.write != "" {
			want = []string{s.write}
		}
		if changed != (s.write != "") || !slices.Equal(api.writes, want) {
			t.Fatalf("%s: changed %v, sent %q, want %q", s.what, changed, api.writes, want)
		}
		if tf.details() != s.want || api.details != s.want {
			t.Fatalf("%s: state %v, API %v, want %v", s.what, tf.details(), api.details, s.want)
		}
	}
}

func TestChannelRunDetailsOnFromTheStart(t *testing.T) {
	api := &fakeChannelAPI{}
	tf := newChannelTF(t, api)
	tf.apply(ntfy("a", true))
	if want := `{"kind":"ntfy","url":"https://ntfy.sh/x","name":"a","include_run_details":true}`; !slices.Equal(api.writes, []string{want}) {
		t.Fatalf("sent %q, want %q", api.writes, want)
	}
	if !tf.details() {
		t.Fatal("not on")
	}
}

func TestChannelImport(t *testing.T) {
	tf := newChannelTF(t, &fakeChannelAPI{name: "a", details: true})
	resp, err := tf.srv.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: "downbeat_channel", ID: "7"})
	tf.ok(err, resp.Diagnostics)
	tf.state = tf.decode(resp.ImportedResources[0].State)
	tf.refresh()
	if !tf.details() {
		t.Fatal("imported as off")
	}
}

// State from before the attribute existed.
func TestChannelStateWithoutRunDetails(t *testing.T) {
	const old = `{"id":"7","kind":"ntfy","url":"https://ntfy.sh/x","user_key":null,"token":null,"name":"a",` +
		`"target":"ntfy.sh/…","signing_secret":null,"created_at":"2027-01-10T03:00:00Z"}`
	for _, tc := range []struct {
		name    string
		refresh bool
		config  map[string]any
		write   string
		want    bool
	}{
		{"not configured", true, ntfy("a", nil), "", true},
		{"configured", true, ntfy("a", false), `{"include_run_details":false}`, false},
		// terraform apply -refresh=false: the state still has no value.
		{"renamed without a refresh", false, ntfy("b", nil), `{"name":"b"}`, true},
		{"configured without a refresh", false, ntfy("a", false), `{"include_run_details":false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeChannelAPI{name: "a", details: true}
			tf := newChannelTF(t, api)
			resp, err := tf.srv.UpgradeResourceState(context.Background(), &tfprotov6.UpgradeResourceStateRequest{
				TypeName: "downbeat_channel", RawState: &tfprotov6.RawState{JSON: []byte(old)}})
			tf.ok(err, resp.Diagnostics)
			tf.state = tf.decode(resp.UpgradedState)
			if tc.refresh {
				tf.refresh()
			}
			tf.apply(tc.config)
			var want []string
			if tc.write != "" {
				want = []string{tc.write}
			}
			if !slices.Equal(api.writes, want) || tf.details() != tc.want {
				t.Fatalf("sent %q, want %q; state %v, want %v", api.writes, want, tf.details(), tc.want)
			}
		})
	}
}

func TestChannelDataSourceRunDetails(t *testing.T) {
	tf := newChannelTF(t, &fakeChannelAPI{name: "a", details: true})
	typ := tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"id": tftypes.String, "kind": tftypes.String, "name": tftypes.String, "include_run_details": tftypes.Bool,
		"target": tftypes.String, "last_error": tftypes.String, "checks": tftypes.Number, "created_at": tftypes.String,
	}}
	vals := map[string]tftypes.Value{}
	for name, at := range typ.AttributeTypes {
		vals[name] = tftypes.NewValue(at, nil)
	}
	vals["id"] = tftypes.NewValue(tftypes.String, "7")
	resp, err := tf.srv.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: "downbeat_channel", Config: tf.encode(tftypes.NewValue(typ, vals))})
	tf.ok(err, resp.Diagnostics)
	got, err := resp.State.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	if v := tf.attrs(got)["include_run_details"]; !v.Equal(tftypes.NewValue(tftypes.Bool, true)) {
		t.Fatalf("include_run_details = %s", v)
	}
}
