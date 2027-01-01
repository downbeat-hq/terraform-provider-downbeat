package provider

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// fakeChannelAPI is a stand-in for the API with one channel.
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
type channelTF struct{ *resourceTF }

func newChannelTF(t *testing.T, api http.Handler) *channelTF {
	t.Helper()
	return &channelTF{newResourceTF(t, "downbeat_channel", api)}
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
	if p := tf.importID("7"); p != "" {
		t.Fatal(p)
	}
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
			tf.upgrade(old)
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
	got, problem := tf.read("downbeat_channel", map[string]any{"id": "7"})
	if problem != "" {
		t.Fatal(problem)
	}
	if v := tf.attrs(got)["include_run_details"]; !v.Equal(tftypes.NewValue(tftypes.Bool, true)) {
		t.Fatalf("include_run_details = %s", v)
	}
}
