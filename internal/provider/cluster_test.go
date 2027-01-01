package provider

import (
	"strings"
	"testing"
)

func TestClusterDataSource(t *testing.T) {
	api := &fakeObjects{path: "/api/v1/clusters", list: "clusters", all: map[string]map[string]any{
		"cl_1": {"id": "cl_1", "name": "prod", "agent_version": "0.1.0", "last_sync_at": "2027-01-10T03:00:00Z", "checks": 7, "created_at": "2027-01-01T00:00:00Z",
			"agents": []any{map[string]any{"id": "ag_1", "namespaces": []any{"billing"}, "version": "0.1.0", "state": "late",
				"last_sync_at": "2027-01-10T03:00:00Z", "checks": 7, "skipped_count": 1,
				"skipped": []any{map[string]any{"namespace": "billing", "name": "odd", "reason": "its schedule never runs"}}}}},
		"cl_2": {"id": "cl_2", "name": "new", "agent_version": "", "last_sync_at": nil, "checks": 0, "created_at": "2027-01-01T00:00:00Z", "agents": []any{}},
	}}
	tf := newResourceTF(t, "downbeat_check", api)
	for _, by := range []map[string]any{{"id": "cl_1"}, {"name": "prod"}} {
		got, p := tf.read("downbeat_cluster", by)
		if p != "" {
			t.Fatal(p)
		}
		want := tfValue(got.Type(), map[string]any{
			"id": "cl_1", "name": "prod", "agent_version": "0.1.0", "last_sync_at": "2027-01-10T03:00:00Z", "checks": 7, "created_at": "2027-01-01T00:00:00Z",
			"agents": []any{map[string]any{"id": "ag_1", "namespaces": []any{"billing"}, "version": "0.1.0", "state": "late",
				"last_sync_at": "2027-01-10T03:00:00Z", "checks": 7, "skipped_count": 1,
				"skipped": []any{map[string]any{"namespace": "billing", "name": "odd", "reason": "its schedule never runs"}}}},
		})
		if !got.Equal(want) {
			t.Errorf("by %v: %s", by, got)
		}
	}
	got, p := tf.read("downbeat_cluster", map[string]any{"name": "new"})
	if a := tf.attrs(got); p != "" || !a["last_sync_at"].IsNull() || a["agents"].IsNull() {
		t.Errorf("no report yet: %q %s", p, got)
	}
	if _, p := tf.read("downbeat_cluster", map[string]any{"name": "gone"}); !strings.Contains(p, `No cluster is named "gone"`) {
		t.Errorf("unknown name: %q", p)
	}
	if _, p := tf.read("downbeat_cluster", map[string]any{"id": "cl_9"}); !strings.Contains(p, "404") {
		t.Errorf("unknown id: %q", p)
	}
}
