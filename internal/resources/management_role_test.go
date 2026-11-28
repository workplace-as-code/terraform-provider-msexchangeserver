package resources

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// validateResource runs ValidateConfig on a configuration made of the given
// attributes; every other attribute is null.
func validateResource(t *testing.T, r resource.ResourceWithValidateConfig, values map[string]tftypes.Value) diag.Diagnostics {
	t.Helper()
	ctx := context.Background()
	var sresp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sresp)
	typ := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	vals := map[string]tftypes.Value{}
	for name, at := range typ.AttributeTypes {
		vals[name] = tftypes.NewValue(at, nil)
	}
	for name, v := range values {
		if _, ok := typ.AttributeTypes[name]; !ok {
			t.Fatalf("attribute %q is not in the schema", name)
		}
		vals[name] = v
	}
	cfg := tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(typ, vals)}
	var resp resource.ValidateConfigResponse
	r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: cfg}, &resp)
	return resp.Diagnostics
}

func str(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

// diagHasError reports whether a diagnostic names the attribute or says it in
// its text.
func diagHasError(d diag.Diagnostics, text string) bool {
	for _, e := range d.Errors() {
		if strings.Contains(e.Summary()+" "+e.Detail(), text) {
			return true
		}
	}
	return false
}

func stringSet(items ...string) types.Set {
	elems := make([]attr.Value, len(items))
	for i, s := range items {
		elems[i] = types.StringValue(s)
	}
	return types.SetValueMust(types.StringType, elems)
}

func cmdletSet(items ...string) tftypes.Value {
	vals := make([]tftypes.Value, len(items))
	for i, s := range items {
		vals[i] = tftypes.NewValue(tftypes.String, s)
	}
	return tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, vals)
}

func paramsMap(cmdlet string, params ...string) tftypes.Value {
	set := make([]tftypes.Value, len(params))
	for i, p := range params {
		set[i] = tftypes.NewValue(tftypes.String, p)
	}
	elem := tftypes.Set{ElementType: tftypes.String}
	return tftypes.NewValue(tftypes.Map{ElementType: elem}, map[string]tftypes.Value{cmdlet: tftypes.NewValue(elem, set)})
}

func TestManagementRoleSchema(t *testing.T) {
	var resp resource.SchemaResponse
	NewManagementRoleResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if _, ok := resp.Schema.Attributes["cmdlets"].(schema.SetAttribute); !ok {
		t.Error("cmdlets must be a set: Exchange returns the cmdlets in its own order")
	}
	if _, ok := resp.Schema.Attributes["cmdlet_parameters"].(schema.MapAttribute); !ok {
		t.Error("cmdlet_parameters must be a map of cmdlet to parameters")
	}
	for _, name := range []string{"name", "parent"} {
		a := resp.Schema.Attributes[name].(schema.StringAttribute)
		if !a.Required || len(a.PlanModifiers) == 0 {
			t.Errorf("%s must be required and replace the role when it changes", name)
		}
	}
	// Exchange Server has no Set-ManagementRole (lab, Task 0): a new description
	// replaces the role.
	description := resp.Schema.Attributes["description"].(schema.StringAttribute)
	replaces := false
	for _, m := range description.PlanModifiers {
		replaces = replaces || strings.Contains(m.Description(context.Background()), "recreate")
	}
	if !replaces {
		t.Error("description must replace the role when it changes: Exchange cannot change it")
	}
}

// TestManagementRoleKeepsTheConfiguredCase: Exchange returns "Get-Mailbox"
// for a configured "get-mailbox"; the state keeps the configured spelling so
// that the plan shows no change.
func TestManagementRoleKeepsTheConfiguredCase(t *testing.T) {
	prior := managementRoleModel{
		Name:             types.StringValue("TF-CI-Role"),
		Parent:           types.StringValue("mail recipients"),
		Cmdlets:          stringSet("get-mailbox", "Set-User"),
		CmdletParameters: types.MapNull(cmdletParametersType),
	}
	out := []byte(`{"Name":"TF-CI-Role","Parent":"Mail Recipients","Description":"",` +
		`"Cmdlets":["Get-Mailbox","Set-User"],"CmdletParameters":{}}`)
	m, err := managementRoleFromAPI(prior, out)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Cmdlets.Equal(prior.Cmdlets) {
		t.Errorf("cmdlets: got %v, want %v", m.Cmdlets, prior.Cmdlets)
	}
	if m.Parent.ValueString() != "mail recipients" {
		t.Errorf("parent: got %v", m.Parent)
	}
	if !m.CmdletParameters.IsNull() {
		t.Errorf("an unset cmdlet_parameters must stay null when no entry is restricted, got %v", m.CmdletParameters)
	}
	if m.ID.ValueString() != "TF-CI-Role" {
		t.Errorf("id: got %v", m.ID)
	}
}

// TestManagementRoleParentNormalized: a custom role whose parent comes back as
// "<org>\<role>" or with a different case shows no diff (review focus 4).
func TestManagementRoleParentNormalized(t *testing.T) {
	for _, returned := range []string{`Contoso\Mail Recipients`, `contoso.com\mail recipients`, `mail recipients`, `Mail Recipients`} {
		prior := managementRoleModel{
			Name:             types.StringValue("TF-CI-Role"),
			Parent:           types.StringValue("Mail Recipients"),
			Cmdlets:          stringSet("Get-Mailbox"),
			CmdletParameters: types.MapNull(cmdletParametersType),
		}
		out := []byte(`{"Name":"TF-CI-Role","Parent":"` + strings.ReplaceAll(returned, `\`, `\\`) +
			`","Cmdlets":["Get-Mailbox"],"CmdletParameters":{}}`)
		m, err := managementRoleFromAPI(prior, out)
		if err != nil {
			t.Fatal(err)
		}
		if !m.Parent.Equal(prior.Parent) {
			t.Errorf("parent returned as %q: state has %v, want the configured %v", returned, m.Parent, prior.Parent)
		}
	}
	// Nothing configured (import): the state gets the role name alone.
	m, err := managementRoleFromAPI(managementRoleModel{}, []byte(`{"Name":"R","Parent":"Contoso\\Mail Recipients","Cmdlets":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Parent.ValueString() != "Mail Recipients" {
		t.Errorf("imported parent = %q, want the role name without the organization", m.Parent.ValueString())
	}
}

// TestManagementRoleReadsRestrictedParameters: a parameter restriction made
// outside Terraform shows in the state.
func TestManagementRoleReadsRestrictedParameters(t *testing.T) {
	prior := managementRoleModel{
		Name:             types.StringValue("TF-CI-Role"),
		Parent:           types.StringValue("Mail Recipients"),
		Cmdlets:          stringSet("Set-User"),
		CmdletParameters: types.MapNull(cmdletParametersType),
	}
	out := []byte(`{"Name":"TF-CI-Role","Parent":"Mail Recipients","Cmdlets":["Set-User"],` +
		`"CmdletParameters":{"Set-User":["Identity","Phone"]}}`)
	m, err := managementRoleFromAPI(prior, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.CmdletParameters.Elements()) != 1 {
		t.Fatalf("cmdlet_parameters: got %v", m.CmdletParameters)
	}
}

// TestManagementRoleParametersNeedTheirCmdlet: a cmdlet of cmdlet_parameters
// must be kept by cmdlets, or the script ignores it and the apply fails.
func TestManagementRoleParametersNeedTheirCmdlet(t *testing.T) {
	r := &managementRoleResource{}
	d := validateResource(t, r, map[string]tftypes.Value{
		"name": str("r"), "parent": str("Mail Recipients"), "cmdlets": cmdletSet("Get-Mailbox"),
		"cmdlet_parameters": paramsMap("Set-User", "Identity"),
	})
	if !diagHasError(d, "cmdlet_parameters") {
		t.Errorf("a cmdlet of cmdlet_parameters missing from cmdlets must be refused, got %v", d)
	}
	d = validateResource(t, r, map[string]tftypes.Value{
		"name": str("r"), "parent": str("Mail Recipients"), "cmdlets": cmdletSet("set-user"),
		"cmdlet_parameters": paramsMap("Set-User", "Identity"),
	})
	if d.HasError() {
		t.Errorf("the case of the cmdlet does not matter, got %v", d)
	}
}

// TestManagementRoleKeepsEntriesEqualToTheParent: Exchange only reports the
// entries whose parameters differ from the parent's; an entry configured with
// all of them stays in the state.
func TestManagementRoleKeepsEntriesEqualToTheParent(t *testing.T) {
	prior := managementRoleModel{
		Name:    types.StringValue("TF-CI-Role"),
		Parent:  types.StringValue("Mail Recipients"),
		Cmdlets: stringSet("Get-User"),
		CmdletParameters: types.MapValueMust(cmdletParametersType, map[string]attr.Value{
			"Get-User": stringSet("Identity"),
		}),
	}
	m, err := managementRoleFromAPI(prior, []byte(`{"Name":"TF-CI-Role","Parent":"Mail Recipients",`+
		`"Cmdlets":["Get-User"],"CmdletParameters":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !m.CmdletParameters.Equal(prior.CmdletParameters) {
		t.Errorf("got %v, want %v", m.CmdletParameters, prior.CmdletParameters)
	}
}

// TestManagementRoleParentRefusesPath: the parent is a role name. A path such as
// "Contoso\Mail Recipients" would never match the leaf name the state keeps,
// so every plan would replace the role: it is refused at plan time.
func TestManagementRoleParentRefusesPath(t *testing.T) {
	var resp resource.SchemaResponse
	NewManagementRoleResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	parent := resp.Schema.Attributes["parent"].(schema.StringAttribute)
	for value, refused := range map[string]bool{
		"Mail Recipients":         false,
		"mail recipients":         false,
		`Contoso\Mail Recipients`: true,
		`\Mail Recipients`:        true,
	} {
		var diags diag.Diagnostics
		for _, v := range parent.Validators {
			var vr validator.StringResponse
			v.ValidateString(context.Background(), validator.StringRequest{
				Path: path.Root("parent"), ConfigValue: types.StringValue(value)}, &vr)
			diags.Append(vr.Diagnostics...)
		}
		if diags.HasError() != refused {
			t.Errorf("parent %q: refused %v, want %v (%v)", value, diags.HasError(), refused, diags)
		}
	}
}
