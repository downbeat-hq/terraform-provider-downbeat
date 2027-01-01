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

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

// The provider can do everything in the API that is configuration. These
// tests hold it to that: they compare the provider's code with
// api/openapi.json, a copy of the API's public description ("make api"
// fetches it again). Whatever the API gets next, a resource or data source
// has to use it, or it goes on one of the two lists below with a reason.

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
}

// notInResource are the fields of request bodies that a resource lacks, as
// "resource field", with a dot before a nested field.
var notInResource = map[string]string{
	"downbeat_check alert_email":  "alert_emails with one address is the same",
	"downbeat_channel all_checks": "an action on the checks there are when the channel is made, not a setting of the channel",
}

func TestProviderCoversAPI(t *testing.T) {
	for _, p := range parityProblems(readAPI(t), readProvider(t), notInTerraform, notInResource) {
		t.Error(p)
	}
}

// The test above must notice what it is there for.
func TestParityNotices(t *testing.T) {
	prov := readProvider(t)
	for _, tc := range []struct {
		name   string
		change func(api apiDoc, ops, fields map[string]string)
		want   string
	}{
		{"a new operation", func(api apiDoc, _, _ map[string]string) {
			api.Paths["/api/v1/things/{id}"] = map[string]apiOperation{"put": {ID: "replaceThing"}}
		}, "replaceThing (PUT /api/v1/things/{id}) is used by no resource"},
		{"a new operation on a known path", func(api apiDoc, _, _ map[string]string) {
			api.Paths["/api/v1/checks"]["delete"] = apiOperation{ID: "deleteChecks"}
		}, "deleteChecks (DELETE /api/v1/checks) is used by no resource"},
		{"an operation that is gone", func(api apiDoc, _, _ map[string]string) {
			delete(api.Paths["/api/v1/checks/{id}"], "patch")
		}, "uses PATCH /api/v1/checks/{}, which the API does not have"},
		{"a new field", func(api apiDoc, _, _ map[string]string) {
			api.schema("CheckPatch").Properties["colour"] = &apiSchema{}
		}, "downbeat_check lacks colour"},
		{"a new nested field", func(api apiDoc, _, _ map[string]string) {
			api.schema("StatusPageCheck").Properties["hidden"] = &apiSchema{}
		}, "downbeat_status_page lacks checks.hidden"},
		{"a field that can only be read", func(api apiDoc, _, _ map[string]string) {
			api.schema("NewStatusPage").Properties["url"] = &apiSchema{}
		}, "downbeat_status_page lacks url"},
		{"a listed operation that is gone", func(api apiDoc, _, _ map[string]string) {
			delete(api.Paths["/api/v1/checks/{id}/events"], "get")
		}, "notInTerraform has listEvents, which the API does not have"},
		{"a listed operation that is used", func(_ apiDoc, ops, _ map[string]string) {
			ops["getCheck"] = "x"
		}, "notInTerraform has getCheck, which is used"},
		{"a listed field that is gone", func(api apiDoc, _, _ map[string]string) {
			delete(api.schema("NewChannel").Properties, "all_checks")
		}, "notInResource has downbeat_channel all_checks, which is not missing"},
		{"a listed field that is there", func(_ apiDoc, _, fields map[string]string) {
			fields["downbeat_check name"] = "x"
		}, "notInResource has downbeat_check name, which is not missing"},
		{"no reason", func(_ apiDoc, ops, _ map[string]string) {
			ops["listPings"] = ""
		}, "notInTerraform gives no reason for listPings"},
	} {
		api, ops, fields := readAPI(t), maps.Clone(notInTerraform), maps.Clone(notInResource)
		tc.change(api, ops, fields)
		got := parityProblems(api, prov, ops, fields)
		if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, tc.want) }) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// parityProblems compares the two sides and returns what is wrong.
func parityProblems(api apiDoc, prov providerUse, skipOps, skipFields map[string]string) (out []string) {
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	ops, ids := map[string]apiOperation{}, map[string]bool{}
	for path, methods := range api.Paths {
		for method, op := range methods {
			key := strings.ToUpper(method) + " " + pathParam.ReplaceAllString(path, "{}")
			ops[key], ids[op.ID] = op, true
			used := prov.uses(key)
			_, skipped := skipOps[op.ID]
			switch {
			case used && skipped:
				add("notInTerraform has %s, which is used: take it off the list", op.ID)
			case !used && !skipped:
				add("%s (%s %s) is used by no resource or data source: add it, or list it in notInTerraform with a reason", op.ID, strings.ToUpper(method), path)
			}
		}
	}
	for id, why := range skipOps {
		if !ids[id] {
			add("notInTerraform has %s, which the API does not have", id)
		}
		if why == "" {
			add("notInTerraform gives no reason for %s", id)
		}
	}
	for typ, keys := range prov.ops {
		for _, key := range keys {
			if _, ok := ops[key]; !ok {
				add("%s uses %s, which the API does not have", typ, key)
			}
		}
	}

	missing := map[string]bool{}
	for typ, res := range prov.resources {
		bodies := 0
		for _, key := range prov.ops[typ] {
			if body := ops[key].RequestBody; body != nil {
				bodies++
				for _, f := range api.missing(body.Content["application/json"].Schema, res.attributes, "") {
					missing[res.name+" "+f] = true
				}
			}
		}
		if bodies == 0 {
			add("%s (%s) sends no request body: the test cannot see what it uses", res.name, typ)
		}
	}
	for f := range missing {
		if _, ok := skipFields[f]; !ok {
			add("%s: the API takes it. Add it, or list it in notInResource with a reason", strings.Replace(f, " ", " lacks ", 1))
		}
	}
	for f, why := range skipFields {
		if !missing[f] {
			add("notInResource has %s, which is not missing", f)
		}
		if why == "" {
			add("notInResource gives no reason for %s", f)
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
	ID          string `json:"operationId"`
	RequestBody *struct {
		Content map[string]struct {
			Schema *apiSchema `json:"schema"`
		} `json:"content"`
	} `json:"requestBody"`
}

type apiSchema struct {
	Ref        string                `json:"$ref"`
	Properties map[string]*apiSchema `json:"properties"`
	Items      *apiSchema            `json:"items"`
	AllOf      []*apiSchema          `json:"allOf"`
	AnyOf      []*apiSchema          `json:"anyOf"`
	OneOf      []*apiSchema          `json:"oneOf"`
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

// missing returns the fields of s that cannot be set with attrs.
func (api apiDoc) missing(s *apiSchema, attrs map[string]schema.Attribute, prefix string) (out []string) {
	if s == nil {
		return nil
	}
	if s.Ref != "" {
		return api.missing(api.schema(strings.TrimPrefix(s.Ref, "#/components/schemas/")), attrs, prefix)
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
		default: // plain: whatever fields the API has inside are missing
			out = append(out, api.missing(field, nil, prefix+name+".")...)
		}
	}
	return out
}

// ---- the provider's side, read from its code ----

// providerUse is what the types of this package do, by Go type.
type providerUse struct {
	ops       map[string][]string // "GET /api/v1/checks/{}"
	resources map[string]resourceUse
}

type resourceUse struct {
	name       string // downbeat_check
	attributes map[string]schema.Attribute
}

func (u providerUse) uses(op string) bool {
	for _, ops := range u.ops {
		if slices.Contains(ops, op) {
			return true
		}
	}
	return false
}

func readProvider(t *testing.T) providerUse {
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

	// Which of those methods each type here calls: r.client.GetCheck(…).
	use := providerUse{ops: map[string][]string{}, resources: map[string]resourceUse{}}
	for _, fn := range methods(t, ".") {
		recv := receiver(fn)
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if sel, isSel := callee(call, ok); isSel {
				if on, ok := sel.X.(*ast.SelectorExpr); ok && on.Sel.Name == "client" {
					use.ops[recv] = append(use.ops[recv], calls[sel.Sel.Name]...)
				}
			}
			return true
		})
	}

	ctx := context.Background()
	for _, newResource := range (&downbeatProvider{}).Resources(ctx) {
		r := newResource()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "downbeat"}, &meta)
		var sr resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &sr)
		use.resources[reflect.TypeOf(r).Elem().Name()] = resourceUse{name: meta.TypeName, attributes: sr.Schema.Attributes}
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
