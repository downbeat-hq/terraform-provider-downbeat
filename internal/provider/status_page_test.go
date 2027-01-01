package provider

import (
	"strings"
	"testing"
)

func fakeStatusPages() *fakeObjects {
	return &fakeObjects{path: "/api/v1/status-pages", list: "status_pages", id: "sp_1", made: func(o map[string]any) {
		o["url"] = "https://downbeat.example/status/" + o["slug"].(string)
	}}
}

func page(slug, title string, more map[string]any) map[string]any {
	out := map[string]any{"slug": slug, "title": title}
	for k, v := range more {
		out[k] = v
	}
	return out
}

func TestStatusPage(t *testing.T) {
	api := fakeStatusPages()
	tf := newResourceTF(t, "downbeat_status_page", api)
	a, b := map[string]any{"check_id": "a", "label": "Invoices"}, map[string]any{"check_id": "b"}
	full := func(checks ...any) map[string]any {
		return page("acme-jobs", "Acme jobs", map[string]any{"description": "Nightly.", "checks": checks})
	}

	tf.apply(page("acme-jobs", "Acme jobs", nil))
	api.sent(t, "only what is required", `POST {"slug":"acme-jobs","title":"Acme jobs","description":"","checks":[]}`)
	tf.want("only what is required", map[string]any{"id": "sp_1", "url": "https://downbeat.example/status/acme-jobs", "description": "", "checks": []any{}})

	tf.apply(full(a, b))
	api.sent(t, "checks", `PATCH {"description":"Nightly.","checks":[{"check_id":"a","label":"Invoices"},{"check_id":"b","label":""}]}`)
	tf.refresh()
	if tf.apply(full(a, b)) {
		t.Fatal("nothing changed, and the plan is not empty")
	}

	tf.apply(full(b, a))
	api.sent(t, "another order", `PATCH {"checks":[{"check_id":"b","label":""},{"check_id":"a","label":"Invoices"}]}`)

	// Changed in the interface: put back.
	api.all["sp_1"]["checks"] = []any{map[string]any{"check_id": "b", "label": "Renamed"}}
	tf.refresh()
	tf.apply(full(b, a))
	api.sent(t, "drift", `PATCH {"checks":[{"check_id":"b","label":""},{"check_id":"a","label":"Invoices"}]}`)

	tf.apply(page("acme-jobs", "Acme jobs", nil))
	api.sent(t, "all taken out", `PATCH {"description":"","checks":[]}`)

	if p := tf.destroy(); p != "" {
		t.Fatal(p)
	}
	api.sent(t, "destroy", "DELETE")
}

// Whatever uses the address sees at plan time whether it changes.
func TestStatusPageURL(t *testing.T) {
	tf := newResourceTF(t, "downbeat_status_page", fakeStatusPages())
	tf.apply(page("acme", "Acme", nil))
	known := func(set map[string]any) bool {
		plan, _ := tf.plan(set)
		return tf.attrs(tf.decode(plan.PlannedState))["url"].IsKnown()
	}
	if !known(page("acme", "Acme Inc", nil)) {
		t.Error("another title makes the address unknown")
	}
	if known(page("acme-inc", "Acme", nil)) {
		t.Error("another slug is planned with the old address")
	}
	tf.apply(page("acme-inc", "Acme", nil))
	tf.want("another slug", map[string]any{"id": "sp_1", "url": "https://downbeat.example/status/acme-inc"})
}

func TestStatusPageImportAndGone(t *testing.T) {
	api := fakeStatusPages()
	tf := newResourceTF(t, "downbeat_status_page", api)
	conf := page("acme", "Acme", map[string]any{"checks": []any{map[string]any{"check_id": "a"}}})
	tf.apply(conf)
	if p := tf.importID("sp_1"); p != "" {
		t.Fatal(p)
	}
	if tf.apply(conf) {
		t.Fatal("not an empty plan after the import")
	}
	delete(api.all, "sp_1")
	tf.refresh()
	if !tf.state.IsNull() {
		t.Fatalf("deleted outside, still in the state: %s", tf.state)
	}
}

func TestStatusPageInvalid(t *testing.T) {
	tf := newResourceTF(t, "downbeat_status_page", fakeStatusPages())
	for _, tc := range []struct {
		conf map[string]any
		want string
	}{
		{page("Acme", "Acme", nil), "lower-case letters"},
		{page("acme--jobs", "Acme", nil), "single hyphens"},
		{page("ab", "Acme", nil), "between 3 and 60"},
		{page("acme", " Acme", nil), "start or end with a space"},
		{page("acme", strings.Repeat("ж", 101), nil), "between 1 and 100"},
		{page("acme", "Acme", map[string]any{"description": "x "}), "start or end with a space"},
	} {
		if p := tf.invalid(tc.conf); !strings.Contains(p, tc.want) {
			t.Errorf("%v: %q, want %q", tc.conf, p, tc.want)
		}
	}
	if p := tf.invalid(page("acme", strings.Repeat("ж", 100), map[string]any{"description": ""})); p != "" {
		t.Errorf("100 letters and an empty description: %s", p)
	}
}
