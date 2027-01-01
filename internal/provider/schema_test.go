package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// TestSchemas checks that the provider and all its schemas are valid,
// without a Downbeat server.
func TestSchemas(t *testing.T) {
	srv, err := protoV6Factories["downbeat"]()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("%s: %s", d.Summary, d.Detail)
	}
	for _, name := range []string{"downbeat_check", "downbeat_channel", "downbeat_service_account", "downbeat_api_key", "downbeat_maintenance_window", "downbeat_status_page", "downbeat_member", "downbeat_alert_email", "downbeat_account"} {
		if resp.ResourceSchemas[name] == nil {
			t.Errorf("missing resource %s", name)
		}
	}
	for _, name := range []string{"downbeat_check", "downbeat_channel", "downbeat_me", "downbeat_cluster"} {
		if resp.DataSourceSchemas[name] == nil {
			t.Errorf("missing data source %s", name)
		}
	}
}
