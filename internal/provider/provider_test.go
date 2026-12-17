package provider

import (
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// Acceptance tests run with TF_ACC=1 against a Downbeat instance given by
// DOWNBEAT_BASE_URL and an admin key in DOWNBEAT_API_KEY. They make and
// delete their own objects, named "tf-acc-...".
var protoV6Factories = map[string]func() (tfprotov6.ProviderServer, error){
	"downbeat": providerserver.NewProtocol6WithError(New("test")()),
}

func preCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("DOWNBEAT_API_KEY") == "" {
		t.Fatal("DOWNBEAT_API_KEY must be set for acceptance tests")
	}
	if os.Getenv("DOWNBEAT_BASE_URL") == "" {
		t.Fatal("DOWNBEAT_BASE_URL must be set for acceptance tests (never run them against production by accident)")
	}
}
