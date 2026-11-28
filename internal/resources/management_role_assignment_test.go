package resources

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestManagementRoleAssignmentSchema(t *testing.T) {
	var resp resource.SchemaResponse
	NewManagementRoleAssignmentResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	// Roles go to role groups only: no user, no policy, no application.
	for _, name := range []string{"app", "user", "policy", "security_group", "custom_resource_scope"} {
		if _, ok := resp.Schema.Attributes[name]; ok {
			t.Errorf("%s must not exist: assignments are managed for role groups only", name)
		}
	}
	for _, name := range []string{"role", "role_group"} {
		a := resp.Schema.Attributes[name].(schema.StringAttribute)
		if !a.Required || len(a.PlanModifiers) == 0 {
			t.Errorf("%s must be required and replace the assignment when it changes", name)
		}
	}
	for _, name := range []string{"custom_recipient_write_scope", "exclusive_recipient_write_scope",
		"recipient_organizational_unit_scope", "custom_config_write_scope", "exclusive_config_write_scope"} {
		if a, ok := resp.Schema.Attributes[name].(schema.StringAttribute); !ok || !a.Optional {
			t.Errorf("%s must be an optional string", name)
		}
	}
}

// Exchange refuses two recipient scopes on one assignment, and two
// configuration scopes; a recipient scope and a configuration scope go
// together (lab, Task 0).
func TestAssignmentScopesExclusive(t *testing.T) {
	r := &managementRoleAssignmentResource{}
	base := func(extra map[string]tftypes.Value) map[string]tftypes.Value {
		values := map[string]tftypes.Value{"role": str("Mail Recipients"), "role_group": str("Paris Helpdesk")}
		for k, v := range extra {
			values[k] = v
		}
		return values
	}
	recipient := []string{"custom_recipient_write_scope", "exclusive_recipient_write_scope",
		"recipient_organizational_unit_scope", "recipient_relative_write_scope"}
	for i, a := range recipient {
		for _, b := range recipient[i+1:] {
			d := validateResource(t, r, base(map[string]tftypes.Value{a: str("Self"), b: str("Paris")}))
			if !diagHasError(d, "recipient scope") {
				t.Errorf("%s with %s must be refused, got %v", a, b, d)
			}
		}
	}
	d := validateResource(t, r, base(map[string]tftypes.Value{
		"custom_config_write_scope": str("Paris servers"), "exclusive_config_write_scope": str("Paris databases"),
	}))
	if !diagHasError(d, "configuration scope") {
		t.Errorf("two configuration scopes must be refused, got %v", d)
	}
	d = validateResource(t, r, base(map[string]tftypes.Value{
		"custom_recipient_write_scope": str("Paris recipients"), "custom_config_write_scope": str("Paris servers"),
	}))
	if d.HasError() {
		t.Errorf("a recipient scope with a configuration scope must be valid, got %v", d)
	}
	d = validateResource(t, r, base(map[string]tftypes.Value{"recipient_relative_write_scope": str("MyGAL")}))
	if !diagHasError(d, "recipient_relative_write_scope") {
		t.Errorf("a relative scope Exchange rejects must be refused at plan time, got %v", d)
	}
	if d := validateResource(t, r, base(map[string]tftypes.Value{"recipient_relative_write_scope": str("Self")})); d.HasError() {
		t.Errorf("Self must be valid, got %v", d)
	}
	// terraform validate runs with unknown variables: `var.x ? scope : null`
	// is unknown, not set (lab, Task 7).
	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	d = validateResource(t, r, base(map[string]tftypes.Value{
		"custom_recipient_write_scope": unknown, "recipient_organizational_unit_scope": unknown,
		"custom_config_write_scope": unknown, "exclusive_config_write_scope": unknown,
	}))
	if d.HasError() {
		t.Errorf("unknown scopes must not count as set, got %v", d)
	}
}

func TestAssignmentFromAPI(t *testing.T) {
	prior := managementRoleAssignmentModel{
		Role:                             types.StringValue("mail recipients"),
		RoleGroup:                        types.StringValue("paris helpdesk"),
		CustomRecipientWriteScope:        types.StringValue("Paris recipients"),
		ExclusiveRecipientWriteScope:     types.StringNull(),
		RecipientOrganizationalUnitScope: types.StringNull(),
		CustomConfigWriteScope:           types.StringNull(),
		ExclusiveConfigWriteScope:        types.StringNull(),
	}
	m, err := managementRoleAssignmentFromAPI(prior, []byte(`{"Name":"Mail Recipients-Paris Helpdesk","Role":"Mail Recipients",`+
		`"RoleGroup":"Paris Helpdesk","CustomRecipientWriteScope":"Paris recipients","ExclusiveRecipientWriteScope":"",`+
		`"RecipientOrganizationalUnitScope":"","CustomConfigWriteScope":"","ExclusiveConfigWriteScope":"",`+
		`"RecipientRelativeWriteScope":"","Enabled":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID.ValueString() != "Mail Recipients-Paris Helpdesk" || m.Name.ValueString() != "Mail Recipients-Paris Helpdesk" {
		t.Errorf("id and name come from Exchange: %v %v", m.ID, m.Name)
	}
	if m.Role.ValueString() != "mail recipients" || m.RoleGroup.ValueString() != "paris helpdesk" {
		t.Errorf("role and role group keep the configured case: %v %v", m.Role, m.RoleGroup)
	}
	if !m.ExclusiveRecipientWriteScope.IsNull() || !m.RecipientOrganizationalUnitScope.IsNull() ||
		!m.CustomConfigWriteScope.IsNull() || !m.ExclusiveConfigWriteScope.IsNull() {
		t.Error("scopes Exchange does not report stay null")
	}
	// With a named scope there is no relative scope: a value there would make
	// the configuration terraform query generates invalid (lab, Task 7).
	if !m.Enabled.ValueBool() || !m.RecipientRelativeWriteScope.IsNull() {
		t.Errorf("enabled comes from Exchange, no relative scope: %v %v", m.Enabled, m.RecipientRelativeWriteScope)
	}
}

// A scope added outside Terraform shows: the scopes are authoritative.
func TestAssignmentFromAPIReadsEveryScope(t *testing.T) {
	m, err := managementRoleAssignmentFromAPI(managementRoleAssignmentModel{}, []byte(`{"Name":"a","Role":"Databases",`+
		`"RoleGroup":"Paris Helpdesk","CustomRecipientWriteScope":"","ExclusiveRecipientWriteScope":"Paris exclusive",`+
		`"RecipientOrganizationalUnitScope":"contoso.com/Paris","CustomConfigWriteScope":"Paris servers",`+
		`"ExclusiveConfigWriteScope":"Paris databases","RecipientRelativeWriteScope":"OU","Enabled":false}`))
	if err != nil {
		t.Fatal(err)
	}
	got := []string{m.ExclusiveRecipientWriteScope.ValueString(), m.RecipientOrganizationalUnitScope.ValueString(),
		m.CustomConfigWriteScope.ValueString(), m.ExclusiveConfigWriteScope.ValueString()}
	want := []string{"Paris exclusive", "contoso.com/Paris", "Paris servers", "Paris databases"}
	if strings.Join(got, "|") != strings.Join(want, "|") || !m.CustomRecipientWriteScope.IsNull() || m.Enabled.ValueBool() {
		t.Errorf("scopes %v, custom recipient %v, enabled %v", got, m.CustomRecipientWriteScope, m.Enabled)
	}
}

// An assignment that does not go to a role group (a policy or a user) can be
// read, as the data source does: the role group is then empty.
func TestAssignmentFromAPIWithoutRoleGroup(t *testing.T) {
	m, err := managementRoleAssignmentFromAPI(managementRoleAssignmentModel{}, []byte(`{"Name":"MyBaseOptions-Default Role Assignment Policy",`+
		`"Role":"MyBaseOptions","RoleGroup":"","RecipientRelativeWriteScope":"Self","Enabled":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !m.RoleGroup.IsNull() {
		t.Errorf("role_group must be null for an assignment to a policy, got %v", m.RoleGroup)
	}
}
