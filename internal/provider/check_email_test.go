package provider

import (
	"strings"
	"testing"
)

const pingAddress = "key@ping-mail.example"

// fakeChecks answers as the API does: always with all three keyword lists,
// and with an address only while ping by email is on.
func fakeChecks(address string) *fakeObjects {
	return &fakeObjects{path: "/api/v1/checks", list: "checks", id: "c1", made: func(o map[string]any) {
		kw, _ := o["email_keywords"].(map[string]any)
		all := map[string]any{"success": []any{}, "fail": []any{}, "start": []any{}}
		for k, v := range kw {
			all[k] = v
		}
		o["email_keywords"] = all
		o["status"], o["ping_url"], o["unconfirmed_emails"] = "up", "https://downbeat.example/ping/key", o["alert_emails"]
		if address != "" {
			o["email_address"] = address
		}
	}}
}

func check(name string, keywords any) map[string]any {
	return map[string]any{"name": name, "interval_seconds": 60, "alert_emails": []any{"ops@example.com"}, "email_keywords": keywords}
}

func keywords(success, fail, start any) map[string]any {
	return map[string]any{"success": success, "fail": fail, "start": start}
}

func TestCheckEmailKeywords(t *testing.T) {
	api := fakeChecks(pingAddress)
	tf := newResourceTF(t, "downbeat_check", api)
	inInterface := func(v map[string]any) func() { return func() { api.all["c1"]["email_keywords"] = v } }
	none := keywords([]any{}, []any{}, []any{})
	for i, s := range []struct {
		what    string
		outside func()
		config  any
		write   string // the keywords sent; none when nothing is
		want    map[string]any
	}{
		{"left out of a new check", nil, nil, "", keywords(nil, nil, nil)},
		{"set in the interface, not configured", inInterface(keywords([]any{"ok"}, []any{}, []any{})), nil, "", keywords([]any{"ok"}, nil, nil)},
		{"configured", nil, keywords(nil, []any{"failed"}, nil), `{"success":[],"fail":["failed"],"start":[]}`, keywords(nil, []any{"failed"}, nil)},
		{"unchanged", nil, keywords(nil, []any{"failed"}, nil), "", keywords(nil, []any{"failed"}, nil)},
		{"one list more in the interface", inInterface(keywords([]any{"ok"}, []any{"failed"}, []any{})), keywords(nil, []any{"failed"}, nil),
			`{"success":[],"fail":["failed"],"start":[]}`, keywords(nil, []any{"failed"}, nil)},
		{"drift is put back", inInterface(none), keywords(nil, []any{"failed"}, nil), `{"success":[],"fail":["failed"],"start":[]}`, keywords(nil, []any{"failed"}, nil)},
		{"taken out of the configuration", nil, nil, "", keywords(nil, []any{"failed"}, nil)},
		{"emptied", nil, map[string]any{}, `{"success":[],"fail":[],"start":[]}`, keywords(nil, nil, nil)},
		{"empty lists", nil, none, `{"success":[],"fail":[],"start":[]}`, none},
		{"empty lists, unchanged", nil, none, "", none},
	} {
		if s.outside != nil {
			s.outside()
		}
		if i > 0 {
			tf.refresh()
		}
		api.writes = nil
		changed := tf.apply(check("a", s.config))
		if changed != (i == 0 || s.write != "") {
			t.Fatalf("%s: changed %v", s.what, changed)
		}
		if s.write == "" {
			if strings.Contains(strings.Join(api.writes, ""), "email_keywords") {
				t.Fatalf("%s: sent %q", s.what, api.writes)
			}
		} else {
			api.sent(t, s.what, `PATCH {"email_keywords":`+s.write+`}`)
		}
		tf.want(s.what, map[string]any{"email_keywords": s.want, "email_address": pingAddress, "unconfirmed_emails": []any{"ops@example.com"}})
	}
}

func TestCheckEmailKeywordsFromTheStart(t *testing.T) {
	api := fakeChecks("")
	tf := newResourceTF(t, "downbeat_check", api)
	tf.apply(check("a", keywords([]any{"succeeded"}, []any{"failed"}, nil)))
	if len(api.writes) != 1 || !strings.Contains(api.writes[0], `"email_keywords":{"success":["succeeded"],"fail":["failed"],"start":[]}`) {
		t.Fatalf("sent %q", api.writes)
	}
	tf.want("ping by email is off", map[string]any{"email_address": nil})
	if p := tf.invalid(check("a", keywords([]any{" x"}, nil, nil))); !strings.Contains(p, "start or end with a space") {
		t.Errorf("a space: %q", p)
	}
	if p := tf.invalid(check("a", keywords([]any{""}, nil, nil))); !strings.Contains(p, "must not be empty") {
		t.Errorf("an empty one: %q", p)
	}
}

// Downbeat switched ping by email on after the last refresh, and the plan only
// takes a list of keywords away, which the framework does not see as a change.
func TestCheckEmailSwitchedOn(t *testing.T) {
	api := fakeChecks("")
	tf := newResourceTF(t, "downbeat_check", api)
	tf.apply(check("a", keywords([]any{"ok"}, []any{"failed"}, nil)))
	tf.want("off", map[string]any{"email_address": nil})
	if tf.apply(check("a", keywords([]any{"ok"}, []any{"failed"}, nil))) {
		t.Fatal("an address that is null is not an empty plan")
	}
	api.made = fakeChecks(pingAddress).made
	tf.apply(check("a", keywords([]any{"ok"}, nil, nil))) // fails if null was planned
	tf.want("on", map[string]any{"email_address": pingAddress})
}

// State that version 0.1.0 wrote: the plan must be empty, whatever the check
// has, also without a refresh.
func TestCheckStateFromBeforeEmail(t *testing.T) {
	const old = `{"id":"c1","name":"a","cron":null,"interval_seconds":60,"time_zone":"UTC","grace_seconds":300,"max_runtime_seconds":0,` +
		`"heartbeat_seconds":0,"assertions":[],"alert_emails":["ops@example.com"],"channel_ids":[],"paused":false,"status":"up",` +
		`"ping_url":"https://downbeat.example/ping/key","created_at":"2027-01-10T03:00:00Z"}`
	for _, refresh := range []bool{true, false} {
		for _, kw := range []map[string]any{keywords([]any{}, []any{}, []any{}), keywords([]any{}, []any{"failed"}, []any{})} {
			api := fakeChecks(pingAddress)
			tf := newResourceTF(t, "downbeat_check", api)
			tf.apply(check("a", kw))
			api.writes = nil
			tf.upgrade(old)
			if refresh {
				tf.refresh()
			}
			if tf.apply(check("a", nil)) || len(api.writes) > 0 {
				t.Fatalf("refresh %v, %v: the plan is not empty, sent %q", refresh, kw, api.writes)
			}
			// A change of something else leaves the keywords alone.
			tf.apply(check("b", nil))
			api.sent(t, "rename", `PATCH {"name":"b"}`)
			tf.want("rename", map[string]any{"email_address": pingAddress})
		}
	}
}

func TestCheckDataSourceEmail(t *testing.T) {
	api := fakeChecks(pingAddress)
	tf := newResourceTF(t, "downbeat_check", api)
	tf.apply(check("a", keywords(nil, []any{"failed"}, nil)))
	got, p := tf.read("downbeat_check", map[string]any{"name": "a"})
	if p != "" {
		t.Fatal(p)
	}
	for name, want := range map[string]any{
		"email_address": pingAddress, "unconfirmed_emails": []any{"ops@example.com"},
		"email_keywords": keywords([]any{}, []any{"failed"}, []any{}), // empty, not null
	} {
		if v := tf.attrs(got)[name]; !v.Equal(tfValue(v.Type(), want)) {
			t.Errorf("%s = %s, want %v", name, v, want)
		}
	}
}

// The status can change between the plan and the end of the apply, so every
// change has to plan it as unknown, also one that only takes keywords away.
func TestCheckStatusUnknownOnChange(t *testing.T) {
	tf := newResourceTF(t, "downbeat_check", fakeChecks(""))
	tf.apply(check("a", keywords([]any{"ok"}, []any{"failed"}, nil)))
	plan, _ := tf.plan(check("a", keywords(nil, []any{"failed"}, nil)))
	planned := tf.attrs(tf.decode(plan.PlannedState))
	if planned["status"].IsKnown() || planned["unconfirmed_emails"].IsKnown() {
		t.Fatalf("status %s, unconfirmed_emails %s", planned["status"], planned["unconfirmed_emails"])
	}
}
