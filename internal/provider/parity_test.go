package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The provider can do everything in the API that is configuration. These
// tests hold it to that: they compare the provider's code with
// api/openapi.json, a copy of the API's public description ("make api"
// fetches it again). Whatever the API gets next, a resource or data source
// has to use it, or it goes on one of the lists below with a reason.
//
// Out of scope: a value that the API no longer takes and a validator still
// does, and limits such as the length of a name.

// notInTerraform are the operations that no resource or data source uses, by
// operationId.
var notInTerraform = map[string]string{
	"ping":         "the job sends it when it runs",
	"pingStart":    "the job sends it when it runs",
	"pingFail":     "the job sends it when it runs",
	"pingExitCode": "the job sends it when it runs",
	"pingLog":      "the job sends it when it runs",

	"listPings":    "a log of what happened, not configuration",
	"getPing":      "a log of what happened, not configuration",
	"listEvents":   "a log of what happened, not configuration",
	"listAuditLog": "a log of what happened, not configuration",

	"getBilling": "the plan and payments are for a person in the interface",

	"syncCluster":   "the Kubernetes agent's own call",
	"deleteCluster": "the Kubernetes agent makes clusters, so Terraform has none to destroy",

	"listMaintenanceWindows": "the resource reads its window by id",
	"listServiceAccounts":    "the resource reads its service account by id",
	"listStatusPages":        "the resource reads its page by id",
	"getMember":              "the resource finds its person by address, among the members and the invites",

	"sendTestPing":    "an action, not configuration",
	"testChannel":     "an action, not configuration",
	"resendInvite":    "an action, not configuration",
	"forgetAgent":     "an action, not configuration",
	"previewNextRuns": "a question about a schedule, not configuration",
	"connectTelegram": "a person has to press Start in Telegram; the data source reads the channel",
}

// notInResource are the fields of request bodies that a resource lacks, as
// "resource field", with a dot before a nested field. A value of a field that
// the resource refuses and the API takes is "resource field=value".
var notInResource = map[string]string{
	"downbeat_check alert_email":  "alert_emails with one address is the same",
	"downbeat_channel all_checks": "an action on the checks there are when the channel is made, not a setting of the channel",
}

// notShown are the fields of answers that neither the resource nor the data
// source of that name shows, written the same way.
var notShown = map[string]string{
	"downbeat_account account":            "its name shows it",
	"downbeat_account role":               "of the key, which downbeat_me shows",
	"downbeat_account kind":               "of the key, which downbeat_me shows",
	"downbeat_account email":              "of a person who is signed in, and the provider has a key",
	"downbeat_account service_account_id": "of the key, which downbeat_me shows",
	"downbeat_account service_account":    "of the key, which downbeat_me shows",
	"downbeat_account key_id":             "of the key, which downbeat_me shows",

	"downbeat_api_key keys":           "the list that the resource finds its key in",
	"downbeat_api_key revoked_at":     "a revoked key leaves the state",
	"downbeat_service_account keys":   "downbeat_api_key manages them",
	"downbeat_me email":               "of a person who is signed in, and the provider has a key",
	"downbeat_member joined_at":       "a log of what happened, not configuration",
	"downbeat_member invited_by":      "a log of what happened, not configuration",
	"downbeat_member sent_at":         "a log of what happened, not configuration",
	"downbeat_member undelivered":     "whether the email arrived, not configuration",
	"downbeat_status_page updated_at": "a log of what happened, not configuration",
	"downbeat_status_page current":    "what the page shows now, not configuration",
}

// skips are the three lists.
type skips struct{ ops, fields, answers map[string]string }

func allSkips() skips {
	return skips{maps.Clone(notInTerraform), maps.Clone(notInResource), maps.Clone(notShown)}
}

func TestProviderCoversAPI(t *testing.T) {
	for _, p := range parityProblems(readAPI(t), registered(t), allSkips()) {
		t.Error(p)
	}
}

// The test above must notice what it is there for.
func TestParityNotices(t *testing.T) {
	prov := registered(t)
	for _, tc := range []struct {
		name   string
		change func(api apiDoc, skip skips)
		want   string
	}{
		{"a new operation", func(api apiDoc, _ skips) {
			api.Paths["/api/v1/things/{id}"] = map[string]apiOperation{"put": {ID: "replaceThing"}}
		}, "replaceThing (PUT /api/v1/things/{id}) is used by no resource"},
		{"a new operation on a known path", func(api apiDoc, _ skips) {
			api.Paths["/api/v1/checks"]["delete"] = apiOperation{ID: "deleteChecks"}
		}, "deleteChecks (DELETE /api/v1/checks) is used by no resource"},
		{"an operation that is gone", func(api apiDoc, _ skips) {
			delete(api.Paths["/api/v1/checks/{id}"], "patch")
		}, "uses PATCH /api/v1/checks/{}, which the API does not have"},
		{"a new field", func(api apiDoc, _ skips) {
			api.schema("CheckPatch").Properties["colour"] = &apiSchema{}
		}, "downbeat_check lacks colour"},
		{"a new nested field", func(api apiDoc, _ skips) {
			api.schema("StatusPageCheckInput").Properties["hidden"] = &apiSchema{}
		}, "downbeat_status_page lacks checks.hidden"},
		{"a field that can only be read", func(api apiDoc, _ skips) {
			api.schema("NewStatusPage").Properties["url"] = &apiSchema{}
		}, "downbeat_status_page lacks url"},
		{"a listed operation that is gone", func(api apiDoc, _ skips) {
			delete(api.Paths["/api/v1/checks/{id}/events"], "get")
		}, "notInTerraform has listEvents, which the API does not have"},
		{"a listed operation that is used", func(_ apiDoc, skip skips) {
			skip.ops["getCheck"] = "x"
		}, "notInTerraform has getCheck, which is used"},
		{"a listed field that is gone", func(api apiDoc, _ skips) {
			delete(api.schema("NewChannel").Properties, "all_checks")
		}, "notInResource has downbeat_channel all_checks, which is not missing"},
		{"a listed field that is there", func(_ apiDoc, skip skips) {
			skip.fields["downbeat_check name"] = "x"
		}, "notInResource has downbeat_check name, which is not missing"},
		{"no reason", func(_ apiDoc, skip skips) {
			skip.ops["listPings"] = ""
		}, "notInTerraform gives no reason for listPings"},
		{"a new value", func(api apiDoc, _ skips) {
			role := api.schema("NewInvite").Properties["role"]
			role.Enum = append(role.Enum, "owner")
		}, "downbeat_member lacks role=owner"},
		{"a new nested value", func(api apiDoc, _ skips) {
			op := api.schema("Assertion").Properties["op"]
			op.Enum = append(op.Enum, "~")
		}, "downbeat_check lacks assertions.op=~"},
		{"a new field in an answer", func(api apiDoc, _ skips) {
			api.schema("Window").Properties["colour"] = &apiSchema{}
		}, "downbeat_maintenance_window does not show colour"},
		{"a new nested field in an answer", func(api apiDoc, _ skips) {
			api.schema("ClusterAgent").Properties["colour"] = &apiSchema{}
		}, "downbeat_cluster does not show agents.colour"},
		{"a new field in a list", func(api apiDoc, _ skips) {
			api.schema("Member").Properties["colour"] = &apiSchema{}
		}, "downbeat_member does not show colour"},
		{"a listed field of an answer that is gone", func(api apiDoc, _ skips) {
			delete(api.schema("StatusPage").Properties, "updated_at")
			delete(api.schema("StatusPageDetail").Properties, "updated_at")
		}, "notShown has downbeat_status_page updated_at, which is not missing"},
	} {
		api, skip := readAPI(t), allSkips()
		tc.change(api, skip)
		got := parityProblems(api, prov, skip)
		if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, tc.want) }) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Code that the provider does not register counts for nothing.
func TestParityNoticesUnregistered(t *testing.T) {
	p, ctx := &downbeatProvider{}, context.Background()
	for _, tc := range []struct{ typ, want string }{
		{"memberResource", "listMembers (GET /api/v1/members) is used by no resource"},
		{"clusterDataSource", "getCluster (GET /api/v1/clusters/{id}) is used by no resource"},
	} {
		resources := slices.DeleteFunc(p.Resources(ctx), func(f func() resource.Resource) bool { return goType(f()) == tc.typ })
		sources := slices.DeleteFunc(p.DataSources(ctx), func(f func() datasource.DataSource) bool { return goType(f()) == tc.typ })
		got := parityProblems(readAPI(t), readProvider(t, resources, sources), allSkips())
		if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, tc.want) }) {
			t.Errorf("without %s: got %q, want %q", tc.typ, got, tc.want)
		}
	}
}

// parityProblems compares the two sides and returns what is wrong.
func parityProblems(api apiDoc, prov map[string]typeUse, skip skips) (out []string) {
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	// Operations.
	ops, unused, ids := map[string]apiOperation{}, map[string]bool{}, map[string]bool{}
	for path, methods := range api.Paths {
		for method, op := range methods {
			key := strings.ToUpper(method) + " " + pathParam.ReplaceAllString(path, "{}")
			ops[key], ids[op.ID] = op, true
			used := false
			for _, use := range prov {
				used = used || slices.Contains(use.ops, key)
			}
			if !used {
				unused[op.ID] = true
				if _, ok := skip.ops[op.ID]; !ok {
					add("%s (%s %s) is used by no resource or data source: add it, or list it in notInTerraform with a reason", op.ID, strings.ToUpper(method), path)
				}
			}
		}
	}
	for id := range skip.ops {
		switch {
		case !ids[id]:
			add("notInTerraform has %s, which the API does not have", id)
		case !unused[id]:
			add("notInTerraform has %s, which is used: take it off the list", id)
		}
	}

	// Fields. An answer may show in the resource or in the data source.
	fields, hidden := map[string]bool{}, map[string]int{}
	named := map[string]int{}
	for _, use := range prov {
		named[use.name]++
	}
	for typ, use := range prov {
		bodies := 0
		for _, key := range use.ops {
			op, ok := ops[key]
			if !ok {
				add("%s uses %s, which the API does not have", typ, key)
			}
			if op.RequestBody != nil && use.attributes != nil {
				bodies++
				for _, f := range api.missing(op.RequestBody.Content["application/json"].Schema, use.attributes, "") {
					fields[use.name+" "+f] = true
				}
			}
		}
		if bodies == 0 && use.attributes != nil {
			add("%s (%s) sends no request body: the test cannot see what it uses", use.name, typ)
		}
		for f := range api.hidden(ops, prov, use) {
			hidden[use.name+" "+f]++
		}
	}
	answers := map[string]bool{}
	for f, n := range hidden {
		if name, _, _ := strings.Cut(f, " "); n == named[name] {
			answers[f] = true
		}
	}
	for _, l := range []struct {
		list, problem, verb string
		missing             map[string]bool
		skip                map[string]string
	}{
		{"notInResource", "the API takes it", " lacks ", fields, skip.fields},
		{"notShown", "the API answers with it", " does not show ", answers, skip.answers},
	} {
		for f := range l.missing {
			if _, ok := l.skip[f]; !ok {
				add("%s: %s. Add it, or list it in %s with a reason", strings.Replace(f, " ", l.verb, 1), l.problem, l.list)
			}
		}
		for f := range l.skip {
			if !l.missing[f] {
				add("%s has %s, which is not missing", l.list, f)
			}
		}
	}

	for list, reasons := range map[string]map[string]string{"notInTerraform": skip.ops, "notInResource": skip.fields, "notShown": skip.answers} {
		for what, why := range reasons {
			if why == "" {
				add("%s gives no reason for %s", list, what)
			}
		}
	}
	slices.Sort(out)
	return out
}

// ---- the API's side ----

var pathParam = regexp.MustCompile(`\{[^}]*\}`)

type apiDoc struct {
	Paths      map[string]map[string]apiOperation `json:"paths"`
	Components struct {
		Schemas map[string]*apiSchema `json:"schemas"`
	} `json:"components"`
}

type apiOperation struct {
	ID          string             `json:"operationId"`
	RequestBody *apiBody           `json:"requestBody"`
	Responses   map[string]apiBody `json:"responses"`
}

type apiBody struct {
	Content map[string]struct {
		Schema *apiSchema `json:"schema"`
	} `json:"content"`
}

type apiSchema struct {
	Ref        string                `json:"$ref"`
	Properties map[string]*apiSchema `json:"properties"`
	Items      *apiSchema            `json:"items"`
	AllOf      []*apiSchema          `json:"allOf"`
	AnyOf      []*apiSchema          `json:"anyOf"`
	OneOf      []*apiSchema          `json:"oneOf"`
	Enum       []any                 `json:"enum"`
}

func readAPI(t *testing.T) apiDoc {
	t.Helper()
	b, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var api apiDoc
	if err := json.Unmarshal(b, &api); err != nil {
		t.Fatal(err)
	}
	if len(api.Paths) == 0 {
		t.Fatal("api/openapi.json has no operations")
	}
	return api
}

func (api apiDoc) schema(name string) *apiSchema { return api.Components.Schemas[name] }

// resolve follows a reference.
func (api apiDoc) resolve(s *apiSchema) *apiSchema {
	for s != nil && s.Ref != "" {
		s = api.schema(strings.TrimPrefix(s.Ref, "#/components/schemas/"))
	}
	return s
}

// missing returns the fields of s that cannot be set with attrs, and the
// values of text fields that their validators refuse.
func (api apiDoc) missing(s *apiSchema, attrs map[string]schema.Attribute, prefix string) (out []string) {
	if s = api.resolve(s); s == nil {
		return nil
	}
	for _, part := range slices.Concat(s.AllOf, s.AnyOf, s.OneOf, []*apiSchema{s.Items}) {
		out = append(out, api.missing(part, attrs, prefix)...)
	}
	for name, field := range s.Properties {
		a, ok := attrs[name]
		if !ok || !a.IsRequired() && !a.IsOptional() {
			out = append(out, prefix+name)
			continue
		}
		switch a := a.(type) {
		case schema.SingleNestedAttribute:
			out = append(out, api.missing(field, a.Attributes, prefix+name+".")...)
		case schema.ListNestedAttribute:
			out = append(out, api.missing(field, a.NestedObject.Attributes, prefix+name+".")...)
		case schema.SetNestedAttribute:
			out = append(out, api.missing(field, a.NestedObject.Attributes, prefix+name+".")...)
		case schema.MapNestedAttribute:
			out = append(out, api.missing(field, a.NestedObject.Attributes, prefix+name+".")...)
		case schema.StringAttribute:
			for _, v := range api.resolve(field).Enum {
				if v, ok := v.(string); ok && refuses(a, v) {
					out = append(out, prefix+name+"="+v)
				}
			}
		default: // plain: whatever fields the API has inside are missing
			out = append(out, api.missing(field, nil, prefix+name+".")...)
		}
	}
	return out
}

func refuses(a schema.StringAttribute, v string) bool {
	var resp validator.StringResponse
	for _, val := range a.Validators {
		val.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(v)}, &resp)
	}
	return resp.Diagnostics.HasError()
}

// hidden returns the fields that use does not show, of the answers to the
// operations that the types of its name use.
func (api apiDoc) hidden(ops map[string]apiOperation, prov map[string]typeUse, use typeUse) map[string]bool {
	out := map[string]bool{}
	for _, other := range prov {
		if other.name != use.name {
			continue
		}
		for _, key := range other.ops {
			for status, answer := range ops[key].Responses {
				s := api.resolve(answer.Content["application/json"].Schema)
				if s == nil || status[0] != '2' {
					continue
				}
				if len(s.Properties) == 1 { // {"checks": […]}
					for _, list := range s.Properties {
						if list.Items != nil {
							s = list.Items
						}
					}
				}
				api.notIn(s, use.shows, "", out)
			}
		}
	}
	return out
}

// notIn adds the fields of s that typ does not have to out.
func (api apiDoc) notIn(s *apiSchema, typ attr.Type, prefix string, out map[string]bool) {
	if s = api.resolve(s); s == nil {
		return
	}
	if list, ok := typ.(attr.TypeWithElementType); ok {
		typ = list.ElementType()
	}
	for _, part := range slices.Concat(s.AllOf, s.AnyOf, s.OneOf, []*apiSchema{s.Items}) {
		api.notIn(part, typ, prefix, out)
	}
	object, _ := typ.(attr.TypeWithAttributeTypes)
	for name, field := range s.Properties {
		var has attr.Type
		if object != nil {
			has = object.AttributeTypes()[name]
		}
		if has == nil {
			out[prefix+name] = true
			continue
		}
		api.notIn(field, has, prefix+name+".", out)
	}
}

// ---- the provider's side, read from its code ----

// typeUse is what a resource or data source does.
type typeUse struct {
	name       string                      // downbeat_check
	ops        []string                    // "GET /api/v1/checks/{}"
	attributes map[string]schema.Attribute // of a resource
	shows      attr.Type
}

func goType(v any) string { return reflect.TypeOf(v).Elem().Name() }

// registered is readProvider for all that the provider has.
func registered(t *testing.T) map[string]typeUse {
	p, ctx := &downbeatProvider{}, context.Background()
	return readProvider(t, p.Resources(ctx), p.DataSources(ctx))
}

// readProvider returns what these resources and data sources do, by Go type.
func readProvider(t *testing.T, resources []func() resource.Resource, sources []func() datasource.DataSource) map[string]typeUse {
	t.Helper()
	// What each method of the client calls: c.do(ctx, http.MethodGet, "/api/…"+…, …).
	calls := map[string][]string{}
	for _, fn := range methods(t, "../client") {
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if sel, isSel := callee(call, ok); isSel && sel.Sel.Name == "do" && len(call.Args) == 5 {
				method, ok := call.Args[1].(*ast.SelectorExpr)
				if !ok {
					t.Fatalf("client.%s: write the method as http.Method…, for this test to read it", fn.Name.Name)
				}
				path, ok := pathOf(call.Args[2])
				if !ok {
					t.Fatalf("client.%s: write the path as strings joined with calls such as url.PathEscape, for this test to read it", fn.Name.Name)
				}
				calls[fn.Name.Name] = append(calls[fn.Name.Name], strings.ToUpper(strings.TrimPrefix(method.Sel.Name, "Method"))+" "+path)
			}
			return true
		})
	}

	ctx, use := context.Background(), map[string]typeUse{}
	for _, newResource := range resources {
		r := newResource()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "downbeat"}, &meta)
		var sr resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &sr)
		use[goType(r)] = typeUse{name: meta.TypeName, attributes: sr.Schema.Attributes, shows: sr.Schema.Type()}
	}
	for _, newSource := range sources {
		d := newSource()
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "downbeat"}, &meta)
		var sr datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &sr)
		use[goType(d)] = typeUse{name: meta.TypeName, shows: sr.Schema.Type()}
	}

	// Which of those methods each of them calls: r.client.GetCheck(…).
	for _, fn := range methods(t, ".") {
		typ := receiver(fn)
		u, ok := use[typ]
		if !ok {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if sel, isSel := callee(call, ok); isSel {
				if on, ok := sel.X.(*ast.SelectorExpr); ok && on.Sel.Name == "client" {
					u.ops = append(u.ops, calls[sel.Sel.Name]...)
				}
			}
			return true
		})
		use[typ] = u
	}
	return use
}

// methods returns the methods in a folder's Go files, tests left out.
func methods(t *testing.T, dir string) (out []*ast.FuncDecl) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Body != nil {
				out = append(out, fn)
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("no methods in %s", dir)
	}
	return out
}

func receiver(fn *ast.FuncDecl) string {
	typ := fn.Recv.List[0].Type
	if p, ok := typ.(*ast.StarExpr); ok {
		typ = p.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func callee(call *ast.CallExpr, ok bool) (*ast.SelectorExpr, bool) {
	if !ok {
		return nil, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return sel, ok
}

// pathOf reads an address such as "/api/v1/checks/"+url.PathEscape(id)+"/pause",
// with {} for each call.
func pathOf(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.CallExpr:
		return "{}", true
	case *ast.BinaryExpr:
		left, ok1 := pathOf(e.X)
		right, ok2 := pathOf(e.Y)
		return left + right, ok1 && ok2 && e.Op == token.ADD
	}
	return "", false
}
