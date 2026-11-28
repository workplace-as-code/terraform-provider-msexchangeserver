package resources

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestRbacSpecs checks the two generic resources of the Exchange RBAC
// delegation: Mailbox servers only (Edge has no RBAC), script and attributes.
func TestRbacSpecs(t *testing.T) {
	scope := specByType(t, "management_scope")
	group := specByType(t, "role_group")
	if scope.edge || scope.singleton || scope.adopted || scope.scriptName() != "object.ps1" {
		t.Errorf("management_scope: edge %v, singleton %v, adopted %v, script %s",
			scope.edge, scope.singleton, scope.adopted, scope.scriptName())
	}
	if group.edge || group.singleton || group.adopted || group.scriptName() != "role_group.ps1" {
		t.Errorf("role_group: edge %v, singleton %v, adopted %v, script %s",
			group.edge, group.singleton, group.adopted, group.scriptName())
	}

	want := map[string][]string{
		"management_scope": {"recipient_restriction_filter", "recipient_root", "server_restriction_filter",
			"database_restriction_filter", "exclusive"},
		"role_group": {"display_name", "description"},
	}
	for typeName, names := range want {
		fields := fieldsByName(specByType(t, typeName))
		if len(fields) != len(names) {
			t.Errorf("%s: %d fields, want %v", typeName, len(fields), names)
		}
		for _, n := range names {
			if _, ok := fields[n]; !ok {
				t.Errorf("%s: no field %s", typeName, n)
			}
		}
	}

	f := fieldsByName(scope)
	for _, n := range []string{"recipient_restriction_filter", "server_restriction_filter", "database_restriction_filter"} {
		if f[n].kind != filterField {
			t.Errorf("management_scope.%s is rewritten by Exchange: it must be a filterField", n)
		}
	}
	if f["recipient_root"].kind != stringField || !f["recipient_root"].caseless {
		t.Error("management_scope.recipient_root: a caseless string (Exchange returns the canonical name)")
	}
	if f["exclusive"].kind != boolField || !f["exclusive"].forceNew {
		t.Error("management_scope.exclusive can only be set by New-ManagementScope: it must replace the scope")
	}
	if scope.planCheck == nil {
		t.Error("management_scope has no planCheck")
	}
}

// Role group members and their managers come from the IAM process: no
// resource reads or writes them, so a member added outside Terraform never
// shows as a change.
func TestNoMembersField(t *testing.T) {
	for _, spec := range objectSpecs {
		for _, f := range spec.fields {
			if f.param == "Members" || f.name == "members" || f.param == "ManagedBy" {
				t.Errorf("%s: %s must not be managed", spec.typeName, f.name)
			}
		}
	}
}

// TestScopeReadsFilterProperties: the filters are written with
// -RecipientRestrictionFilter, -ServerRestrictionFilter and
// -DatabaseRestrictionFilter, but Get-ManagementScope returns them as
// RecipientFilter, ServerFilter and DatabaseFilter. Reading the parameter name
// would always give "" and hide any change made outside Terraform.
func TestScopeReadsFilterProperties(t *testing.T) {
	r := newObjectResource(specByType(t, "management_scope"))().(*objectResource)
	raw, _ := base64.StdEncoding.DecodeString(r.params("Get", "TF-CI-Scope", nil)["Properties"])
	for _, want := range []string{`"RecipientFilter"`, `"ServerFilter"`, `"DatabaseFilter"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("Properties must ask for %s, got %s", want, raw)
		}
	}
	if strings.Contains(string(raw), "RestrictionFilter") {
		t.Errorf("Properties must not ask for a parameter name, got %s", raw)
	}
	got := r.filtersOf([]byte(`{"Name":"S","RecipientFilter":"A -eq 1","ServerFilter":"B -eq 2","DatabaseFilter":""}`))
	if got["recipient_restriction_filter"] != "A -eq 1" || got["server_restriction_filter"] != "B -eq 2" ||
		got["database_restriction_filter"] != "" {
		t.Errorf("filtersOf = %v", got)
	}
}

const (
	scopeConfiguredFilter = "Department -eq 'Paris'"
	scopeRewrittenFilter  = "((Department -eq 'Paris'))"
)

func scopeOutput(filter string) []byte {
	return []byte(`{"Name":"Paris recipients","RecipientFilter":"` + filter +
		`","RecipientRoot":"contoso.com/Paris","ServerFilter":"","DatabaseFilter":"","Exclusive":false}`)
}

// Exchange rewrites a filter with parentheses: the configured text stays in
// the state while Exchange returns what it wrote, and an outside change shows.
func TestScopeFilterKeepsConfiguredText(t *testing.T) {
	r := newObjectResource(specByType(t, "management_scope"))().(*objectResource)
	prior := mustObject(t, r, map[string]string{
		"name": "Paris recipients", "recipient_restriction_filter": scopeConfiguredFilter,
		"recipient_root": "contoso.com/Paris",
	})
	recorded := map[string]string{"recipient_restriction_filter": scopeRewrittenFilter}

	state, diags := r.fromAPI(prior, scopeOutput(scopeRewrittenFilter), recorded)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if got := state.Attributes()["recipient_restriction_filter"].(types.String).ValueString(); got != scopeConfiguredFilter {
		t.Errorf("recipient_restriction_filter = %q, want the configured text", got)
	}

	other := "((Department -eq 'Lyon'))"
	state, _ = r.fromAPI(prior, scopeOutput(other), recorded)
	if got := state.Attributes()["recipient_restriction_filter"].(types.String).ValueString(); got != other {
		t.Errorf("recipient_restriction_filter = %q, want Exchange's text after an outside change", got)
	}
}

func scopeAttrs(values map[string]string) map[string]attr.Value {
	out := map[string]attr.Value{}
	for _, n := range []string{"recipient_restriction_filter", "recipient_root", "server_restriction_filter",
		"database_restriction_filter"} {
		out[n] = types.StringNull()
	}
	for k, v := range values {
		out[k] = types.StringValue(v)
	}
	return out
}

// Exchange takes one family of filters per scope: recipients, or servers, or
// databases. The plan is refused before any call.
func TestScopeRefusesTwoFamilies(t *testing.T) {
	check := specByType(t, "management_scope").planCheck
	cases := []struct {
		name    string
		config  map[string]string
		state   map[string]attr.Value
		refused bool
	}{
		{"recipient only", map[string]string{"recipient_restriction_filter": "A -eq 1", "recipient_root": "contoso.com/Paris"}, nil, false},
		{"server only", map[string]string{"server_restriction_filter": "Name -like 'EX*'"}, nil, false},
		{"database only", map[string]string{"database_restriction_filter": "Name -like 'DB*'"}, nil, false},
		{"recipient and server", map[string]string{"recipient_restriction_filter": "A -eq 1",
			"server_restriction_filter": "Name -like 'EX*'"}, nil, true},
		{"recipient and database", map[string]string{"recipient_restriction_filter": "A -eq 1",
			"database_restriction_filter": "Name -like 'DB*'"}, nil, true},
		{"server and database", map[string]string{"server_restriction_filter": "Name -like 'EX*'",
			"database_restriction_filter": "Name -like 'DB*'"}, nil, true},
		{"root with server", map[string]string{"recipient_root": "contoso.com/Paris",
			"server_restriction_filter": "Name -like 'EX*'"}, nil, true},
		{"no filter on creation", map[string]string{}, nil, true},
		{"root without filter on creation", map[string]string{"recipient_root": "contoso.com/Paris"}, nil, true},
		{"root without filter on update", map[string]string{"recipient_root": "contoso.com/Paris"},
			scopeAttrs(map[string]string{"recipient_restriction_filter": "A -eq 1"}), false},
		{"no filter on update", map[string]string{}, scopeAttrs(map[string]string{"recipient_restriction_filter": "A -eq 1"}), false},
	}
	for _, c := range cases {
		config := scopeAttrs(c.config)
		if d := check(config, config, c.state); d.HasError() != c.refused {
			t.Errorf("%s: refused %v, want %v (%v)", c.name, d.HasError(), c.refused, d)
		}
	}

	unknown := scopeAttrs(map[string]string{"recipient_restriction_filter": "A -eq 1"})
	unknown["server_restriction_filter"] = types.StringUnknown()
	if d := check(unknown, unknown, nil); d.HasError() {
		t.Errorf("an unknown value cannot be judged at plan time: %v", d)
	}
}

// A bool that only New- accepts must replace the object when it changes, or
// the update sends nothing and Terraform reports an inconsistent result.
func TestForceNewBoolReplaces(t *testing.T) {
	var resp resource.SchemaResponse
	newObjectResource(specByType(t, "management_scope"))().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	a, ok := resp.Schema.Attributes["exclusive"].(schema.BoolAttribute)
	if !ok || len(a.PlanModifiers) < 2 {
		t.Errorf("exclusive must have a replace plan modifier, got %+v", a.PlanModifiers)
	}
}

// TestScopeRootNeedsFilter: New-ManagementScope takes -RecipientRoot only with
// -RecipientRestrictionFilter, so a scope created with a root and no filter is
// refused at plan time (an update may change the root alone).
func TestScopeRootNeedsFilter(t *testing.T) {
	check := specByType(t, "management_scope").planCheck
	config := scopeAttrs(map[string]string{"recipient_root": "contoso.com/Paris"})
	d := check(config, config, nil)
	if !d.HasError() || !diagHasError(d, "recipient_restriction_filter") {
		t.Errorf("a root without a filter must be refused on creation, naming the filter: %v", d)
	}
	state := scopeAttrs(map[string]string{"recipient_restriction_filter": "A -eq 1"})
	if d := check(config, config, state); d.HasError() {
		t.Errorf("an update may change the root alone: %v", d)
	}
}
