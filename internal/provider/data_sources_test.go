package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

// readCheck reads the check data source against a server that answers body.
func readCheck(t *testing.T, body string) tfsdk.State {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	ctx := context.Background()
	d := &checkDataSource{client: client.New(srv.URL, "dbk_test", "test")}
	var sr datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &sr)
	typ := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	vals := map[string]tftypes.Value{}
	for name, at := range typ.AttributeTypes {
		vals[name] = tftypes.NewValue(at, nil)
	}
	vals["id"] = tftypes.NewValue(tftypes.String, "c1")
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(typ, vals)}}, &resp)
	for _, x := range resp.Diagnostics {
		t.Fatalf("%s: %s", x.Summary(), x.Detail())
	}
	return resp.State
}

func TestCheckDataSourceState(t *testing.T) {
	for _, tc := range []struct{ name, body, status, lastPing, runStarted, deadline string }{
		{"new check", `{"id":"c1","status":"new","last_ping_at":null,"run_started_at":null,"next_deadline":"2027-01-10T03:05:00Z"}`,
			"new", "", "", "2027-01-10T03:05:00Z"},
		{"down with a run in progress", `{"id":"c1","status":"down","last_ping_at":"2027-01-10T03:00:00Z","run_started_at":"2027-01-10T03:00:00Z","next_deadline":"2027-01-10T04:00:00Z"}`,
			"down", "2027-01-10T03:00:00Z", "2027-01-10T03:00:00Z", "2027-01-10T04:00:00Z"},
		// Downbeat can add statuses and fields.
		{"unknown status and field", `{"id":"c1","status":"sleeping","next_deadline":null,"added_later":{"a":1}}`,
			"sleeping", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := readCheck(t, tc.body)
			for attr, want := range map[string]string{
				"status": tc.status, "last_ping_at": tc.lastPing, "run_started_at": tc.runStarted, "next_deadline": tc.deadline,
			} {
				var got types.String
				if d := state.GetAttribute(context.Background(), path.Root(attr), &got); d.HasError() {
					t.Fatalf("%s: %v", attr, d)
				}
				if got.ValueString() != want || got.IsNull() != (want == "") {
					t.Errorf("%s = %s, want %q", attr, got, want)
				}
			}
		})
	}
}
