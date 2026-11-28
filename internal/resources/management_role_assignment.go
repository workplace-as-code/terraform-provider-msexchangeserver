package resources

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/workplace-as-code/terraform-provider-msexchangeserver/internal/client"
)

var (
	_ resource.Resource                   = &managementRoleAssignmentResource{}
	_ resource.ResourceWithImportState    = &managementRoleAssignmentResource{}
	_ resource.ResourceWithValidateConfig = &managementRoleAssignmentResource{}
)

// managementRoleAssignmentResource gives a management role to a custom role
// group, optionally limited by a recipient scope and a configuration scope.
// The scopes are authoritative: a scope added outside Terraform shows as a
// change, since the scope is what limits the assignment. The script refuses to
// create, change or remove an assignment of a built-in role group, a
// delegating assignment, or an assignment of a policy or a user; the data
// source reads any of them.
type managementRoleAssignmentResource struct {
	client *client.Client
}

type managementRoleAssignmentModel struct {
	ID                               types.String `tfsdk:"id"`
	Name                             types.String `tfsdk:"name"`
	Role                             types.String `tfsdk:"role"`
	RoleGroup                        types.String `tfsdk:"role_group"`
	CustomRecipientWriteScope        types.String `tfsdk:"custom_recipient_write_scope"`
	ExclusiveRecipientWriteScope     types.String `tfsdk:"exclusive_recipient_write_scope"`
	RecipientOrganizationalUnitScope types.String `tfsdk:"recipient_organizational_unit_scope"`
	RecipientRelativeWriteScope      types.String `tfsdk:"recipient_relative_write_scope"`
	CustomConfigWriteScope           types.String `tfsdk:"custom_config_write_scope"`
	ExclusiveConfigWriteScope        types.String `tfsdk:"exclusive_config_write_scope"`
	Enabled                          types.Bool   `tfsdk:"enabled"`
}

type managementRoleAssignmentAPIResponse struct {
	Name                             string `json:"Name"`
	Role                             string `json:"Role"`
	RoleGroup                        string `json:"RoleGroup"`
	CustomRecipientWriteScope        string `json:"CustomRecipientWriteScope"`
	ExclusiveRecipientWriteScope     string `json:"ExclusiveRecipientWriteScope"`
	RecipientOrganizationalUnitScope string `json:"RecipientOrganizationalUnitScope"`
	RecipientRelativeWriteScope      string `json:"RecipientRelativeWriteScope"`
	CustomConfigWriteScope           string `json:"CustomConfigWriteScope"`
	ExclusiveConfigWriteScope        string `json:"ExclusiveConfigWriteScope"`
	Enabled                          bool   `json:"Enabled"`
}

// relativeWriteScopes are the values of recipient_relative_write_scope that
// New- and Set-ManagementRoleAssignment accept (lab, Exchange Server SE).
var relativeWriteScopes = []string{"None", "Organization", "Self", "MyDistributionGroups", "MailboxICanDelegate"}

func NewManagementRoleAssignmentResource() resource.Resource {
	return &managementRoleAssignmentResource{}
}

func (r *managementRoleAssignmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_management_role_assignment"
}

func (r *managementRoleAssignmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{caseInsensitive(), stringplanmodifier.RequiresReplace()}
	scope := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Optional: true, MarkdownDescription: desc,
			Validators: []validator.String{stringvalidator.LengthAtLeast(1)}}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a management role assignment (`New-ManagementRoleAssignment`): gives a role to a " +
			"custom role group, optionally limited to the recipients of a scope and to the servers or databases of a " +
			"configuration scope. The scopes are authoritative: a scope added outside Terraform shows as a change.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The assignment name.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Name of the assignment. Exchange names it `<role>-<role group>` when it is not set. " +
					"Changing it creates a new assignment.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"role": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "The management role: a built-in role or a `msexchangeserver_management_role`. " +
					"The provider's account needs a delegating assignment of it or of its parent role. " +
					"Changing it creates a new assignment.",
				PlanModifiers: replace,
			},
			"role_group": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Name of the custom role group that gets the role, for example a " +
					"`msexchangeserver_role_group`. Built-in role groups are refused. Changing it creates a new assignment.",
				PlanModifiers: replace,
			},
			"custom_recipient_write_scope": scope("Management scope (`msexchangeserver_management_scope`) that limits " +
				"the recipients the role can change."),
			"exclusive_recipient_write_scope": scope("Exclusive management scope that limits the recipients the role can change."),
			"recipient_organizational_unit_scope": scope("Organizational unit, as a canonical name such as " +
				"`contoso.com/Paris`, that limits the recipients the role can change."),
			"recipient_relative_write_scope": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Built-in recipient scope, one of `" + strings.Join(relativeWriteScopes, "`, `") + "`, " +
					"when no other recipient scope is set. Null when another recipient scope is set.",
			},
			"custom_config_write_scope": scope("Management scope that limits the servers or databases the role can change."),
			"exclusive_config_write_scope": scope("Exclusive management scope that limits the servers or databases " +
				"the role can change."),
			"enabled": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Whether the assignment applies. A new assignment is enabled unless this is `false`.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// ValidateConfig refuses what Exchange refuses (lab, Task 0): two recipient
// scopes on one assignment, two configuration scopes, and a relative scope
// that New-ManagementRoleAssignment does not take. A recipient scope and a
// configuration scope go together.
func (r *managementRoleAssignmentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg managementRoleAssignmentModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Unknown values (terraform validate runs with unknown variables) are not
	// counted: the check runs again at plan time, once they are known.
	count := func(values ...types.String) int {
		n := 0
		for _, v := range values {
			if known(v) {
				n++
			}
		}
		return n
	}
	if count(cfg.CustomRecipientWriteScope, cfg.ExclusiveRecipientWriteScope, cfg.RecipientOrganizationalUnitScope,
		cfg.RecipientRelativeWriteScope) > 1 {
		resp.Diagnostics.AddAttributeError(path.Root("custom_recipient_write_scope"), "More than one recipient scope",
			"Set at most one of custom_recipient_write_scope, exclusive_recipient_write_scope, "+
				"recipient_organizational_unit_scope and recipient_relative_write_scope.")
	}
	if count(cfg.CustomConfigWriteScope, cfg.ExclusiveConfigWriteScope) > 1 {
		resp.Diagnostics.AddAttributeError(path.Root("custom_config_write_scope"), "More than one configuration scope",
			"Set at most one of custom_config_write_scope and exclusive_config_write_scope.")
	}
	if v := cfg.RecipientRelativeWriteScope; known(v) && !containsFold(relativeWriteScopes, v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("recipient_relative_write_scope"), "Unsupported recipient_relative_write_scope",
			"Exchange accepts only "+strings.Join(relativeWriteScopes, ", ")+".")
	}
}

func (r *managementRoleAssignmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := clientFromProviderData(req, resp); c != nil {
		r.client = c
	}
}

// values encodes the assignment for the script as base64 JSON. A scope left
// out is sent as "": the script removes it.
func (r *managementRoleAssignmentResource) values(m managementRoleAssignmentModel) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	v := map[string]any{
		"Role":                             m.Role.ValueString(),
		"RoleGroup":                        m.RoleGroup.ValueString(),
		"CustomRecipientWriteScope":        m.CustomRecipientWriteScope.ValueString(),
		"ExclusiveRecipientWriteScope":     m.ExclusiveRecipientWriteScope.ValueString(),
		"RecipientOrganizationalUnitScope": m.RecipientOrganizationalUnitScope.ValueString(),
		"CustomConfigWriteScope":           m.CustomConfigWriteScope.ValueString(),
		"ExclusiveConfigWriteScope":        m.ExclusiveConfigWriteScope.ValueString(),
	}
	if known(m.Name) {
		v["Name"] = m.Name.ValueString()
	}
	if known(m.RecipientRelativeWriteScope) {
		v["RecipientRelativeWriteScope"] = m.RecipientRelativeWriteScope.ValueString()
	}
	if known(m.Enabled) {
		v["Enabled"] = m.Enabled.ValueBool()
	}
	raw, err := json.Marshal(v)
	if err != nil {
		diags.AddError("Failed to encode the assignment", err.Error())
	}
	return base64.StdEncoding.EncodeToString(raw), diags
}

func (r *managementRoleAssignmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan managementRoleAssignmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, "Create", "", plan, &resp.State, &resp.Diagnostics)
}

func (r *managementRoleAssignmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state managementRoleAssignmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, "Update", state.ID.ValueString(), plan, &resp.State, &resp.Diagnostics)
}

func (r *managementRoleAssignmentResource) write(ctx context.Context, action, id string, plan managementRoleAssignmentModel, state stateSetter, diags diagAppender) {
	values, d := r.values(plan)
	diags.Append(d...)
	if d.HasError() {
		return
	}
	output, err := r.client.RunScript(ctx, "management_role_assignment.ps1", map[string]string{
		"Action": action, "Identity": id, "Values": values,
	})
	if err != nil {
		diags.AddError("Failed to write management role assignment", err.Error())
		return
	}
	m, err := managementRoleAssignmentFromAPI(plan, output)
	if err != nil {
		diags.AddError("Failed to parse PowerShell response", err.Error())
		return
	}
	diags.Append(state.Set(ctx, m)...)
}

func (r *managementRoleAssignmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior managementRoleAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	output, err := r.client.RunScript(ctx, "management_role_assignment.ps1", map[string]string{
		"Action": "Get", "Identity": prior.ID.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to read management role assignment", err.Error())
		return
	}
	if client.IsNotFound(output) {
		resp.State.RemoveResource(ctx)
		return
	}
	m, err := managementRoleAssignmentFromAPI(prior, output)
	if err != nil {
		resp.Diagnostics.AddError("Failed to parse PowerShell response", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *managementRoleAssignmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state managementRoleAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.client.RunScript(ctx, "management_role_assignment.ps1", map[string]string{
		"Action": "Delete", "Identity": state.ID.ValueString(),
	}); err != nil {
		resp.Diagnostics.AddError("Failed to delete management role assignment", err.Error())
	}
}

func (r *managementRoleAssignmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// managementRoleAssignmentFromAPI builds the state from the bridge response;
// prior keeps the configured case of the role, the role group and the scopes.
func managementRoleAssignmentFromAPI(prior managementRoleAssignmentModel, output []byte) (managementRoleAssignmentModel, error) {
	var a managementRoleAssignmentAPIResponse
	if err := json.Unmarshal(output, &a); err != nil {
		return prior, err
	}
	m := prior
	m.ID = types.StringValue(a.Name)
	m.Name = types.StringValue(a.Name)
	m.Role = foldString(prior.Role, a.Role)
	m.RoleGroup = foldOrNull(prior.RoleGroup, a.RoleGroup)
	m.CustomRecipientWriteScope = foldOrNull(prior.CustomRecipientWriteScope, a.CustomRecipientWriteScope)
	m.ExclusiveRecipientWriteScope = foldOrNull(prior.ExclusiveRecipientWriteScope, a.ExclusiveRecipientWriteScope)
	m.RecipientOrganizationalUnitScope = foldOrNull(prior.RecipientOrganizationalUnitScope, a.RecipientOrganizationalUnitScope)
	m.RecipientRelativeWriteScope = foldOrNull(prior.RecipientRelativeWriteScope, a.RecipientRelativeWriteScope)
	m.CustomConfigWriteScope = foldOrNull(prior.CustomConfigWriteScope, a.CustomConfigWriteScope)
	m.ExclusiveConfigWriteScope = foldOrNull(prior.ExclusiveConfigWriteScope, a.ExclusiveConfigWriteScope)
	m.Enabled = types.BoolValue(a.Enabled)
	return m, nil
}

// foldOrNull is foldString for an optional attribute: no value from Exchange
// gives null.
func foldOrNull(prior types.String, api string) types.String {
	if api == "" {
		return types.StringNull()
	}
	return foldString(prior, api)
}
