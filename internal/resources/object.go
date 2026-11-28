package resources

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/workplace-as-code/terraform-provider-msexchangeserver/internal/client"
)

// Generic resources for Exchange objects managed with plain New/Get/Set/Remove
// cmdlets (retention policy tags, ...) and for organization-wide settings managed
// with Get/Set only (transport config, ...).
//
// A resource is described by an objectSpec: its cmdlet noun and a list of
// fields, each mapping a Terraform attribute to a cmdlet parameter. The bridge
// script (object.ps1 by default) receives the values as JSON and calls
// <verb>-<noun>, so adding a simple resource only takes a spec.
//
// Every field is Optional + Computed: an attribute left out of the
// configuration keeps its current Exchange value and is recorded in state
// (see partial.go).

type fieldKind int

const (
	boolField fieldKind = iota
	stringField
	int64Field
	enumField
	listField
	daysField    // Exchange time span, exposed as a number of days
	minutesField // Exchange time span shorter than a day or not a whole number of days, in minutes
	sizeField    // Exchange size (ByteQuantifiedSize), exposed in megabytes; 0 is Unlimited
	limitField   // Exchange count that accepts Unlimited; 0 is Unlimited
	setField     // multi-valued property whose order Exchange does not keep
	// filterField is an OPATH recipient filter, which Exchange rewrites (it
	// adds parentheses). The state keeps the configured text while Exchange
	// returns the text it returned after the last write, recorded in private
	// state.
	filterField
)

// field maps one Terraform attribute to one cmdlet parameter and property.
type field struct {
	name       string // Terraform attribute, snake_case
	param      string // cmdlet parameter and, unless property is set, object property
	kind       fieldKind
	desc       string
	values     []string // enumField only
	validators []validator.Int64
	forceNew   bool   // changing the value replaces the object
	readOnly   bool   // shown, never set (see readOnlyAttr)
	coupled    string // group of settings Exchange changes together (see coupledAttr)
	// zeroTimeSpan: a daysField whose 0 Exchange stores as 00:00:00 (no age
	// limit) and refuses as $null (see logAgeAttr).
	zeroTimeSpan bool
	nonEmpty     bool // stringField that refuses "" (see pathAttr)
	// changedElsewhere: another resource changes it (see changedElsewhereAttr).
	changedElsewhere bool
	caseless         bool // stringField compared without regard to case (see caselessAttr)
	reference        bool // name of another object (see referenceAttr)
	// property is the object property Get- returns the value in, when it is not
	// the name of the parameter (a management scope is written with
	// -RecipientRestrictionFilter and read as RecipientFilter).
	property string
}

// readProp is the property the script returns the value in.
func (f field) readProp() string {
	if f.property != "" {
		return f.property
	}
	return f.param
}

// filterAttr is an OPATH recipient filter such as RecipientFilter.
func filterAttr(name, param, desc string) field {
	return field{name: name, param: param, kind: filterField, desc: desc}
}

// referenceAttr is the name of another Exchange object, or a set of names.
// Exchange accepts it in any case or as an identity ("\Sites\Paris") and
// reads it back as the plain name: the state keeps the configured spelling
// while its last part names the same object (see foldReference).
func referenceAttr(f field) field {
	f.reference = true
	return f
}

// caselessAttr is a string that Exchange may return in another case (a
// canonical name such as contoso.com/Paris): the state keeps the configured case.
func caselessAttr(f field) field {
	f.caseless = true
	return f
}

// coupledAttr puts f in a group of settings that Exchange changes together:
// Set-OwaVirtualDirectory -FormsAuthentication $true also sets Basic and turns
// Digest and Windows off. When a configured member of the group changes, the
// members left out of the configuration are planned unknown (coupledUnknown).
func coupledAttr(group string, f field) field {
	f.coupled = group
	return f
}

// unknownValue is the unknown value of the attribute's type.
func (f field) unknownValue() attr.Value {
	switch f.attrType() {
	case types.BoolType:
		return types.BoolUnknown()
	case types.Int64Type:
		return types.Int64Unknown()
	case types.StringType:
		return types.StringUnknown()
	}
	if f.kind == setField {
		return types.SetUnknown(types.StringType)
	}
	return types.ListUnknown(types.StringType)
}

// coupledUnknown returns the plan attributes with the unconfigured members of
// each coupled group set to unknown, for the groups in which a configured
// member changes. The others keep their planned value.
func coupledUnknown(fields []field, plan, state, config map[string]attr.Value) map[string]attr.Value {
	out := make(map[string]attr.Value, len(plan))
	for k, v := range plan {
		out[k] = v
	}
	changed := map[string]bool{}
	for _, f := range fields {
		if f.coupled == "" || !isSet(config[f.name]) {
			continue
		}
		if p, s := plan[f.name], state[f.name]; p != nil && (s == nil || !p.Equal(s)) {
			changed[f.coupled] = true
		}
	}
	for _, f := range fields {
		if f.coupled != "" && changed[f.coupled] && !isSet(config[f.name]) {
			out[f.name] = f.unknownValue()
		}
	}
	return out
}

// changedElsewhereAttr marks f as a setting that another resource changes:
// binding a certificate to POP3 with msexchangeserver_exchange_certificate_services
// sets X509CertificateName. Left out of the configuration, it is planned
// unknown whenever the resource is updated (changedElsewhereUnknown): an apply
// that binds the certificate and updates the settings would otherwise read
// another value than planned.
func changedElsewhereAttr(f field) field {
	f.changedElsewhere = true
	return f
}

// changedElsewhereUnknown returns the plan attributes with the unconfigured
// changedElsewhere fields set to unknown when a configured attribute changes.
func changedElsewhereUnknown(fields []field, plan, state, config map[string]attr.Value) map[string]attr.Value {
	out := make(map[string]attr.Value, len(plan))
	for k, v := range plan {
		out[k] = v
	}
	updated := false
	for _, f := range fields {
		if p, s := plan[f.name], state[f.name]; isSet(config[f.name]) && p != nil && (s == nil || !p.Equal(s)) {
			updated = true
		}
	}
	if !updated {
		return out
	}
	for _, f := range fields {
		if f.changedElsewhere && !isSet(config[f.name]) {
			out[f.name] = f.unknownValue()
		}
	}
	return out
}

func isSet(v attr.Value) bool { return v != nil && !v.IsNull() }

// readOnlyAttr turns f into an attribute that Terraform shows but never sets,
// such as a setting that another tool manages (Extended Protection). It wraps
// any constructor: readOnlyAttr(enumAttr(...)).
func readOnlyAttr(f field) field {
	f.readOnly = true
	return f
}

func boolAttr(name, param, desc string) field {
	return field{name: name, param: param, kind: boolField, desc: desc}
}

func stringAttr(name, param, desc string) field {
	return field{name: name, param: param, kind: stringField, desc: desc}
}

func listAttr(name, param, desc string) field {
	return field{name: name, param: param, kind: listField, desc: desc}
}

func int64Attr(name, param, desc string, validators ...validator.Int64) field {
	return field{name: name, param: param, kind: int64Field, desc: desc, validators: validators}
}

// setAttr is a multi-valued property that Exchange returns in its own order
// (bindings, IP ranges, flags such as PermissionGroups): a set, so that the
// order of the configuration never shows as a change.
func setAttr(name, param, desc string) field {
	return field{name: name, param: param, kind: setField, desc: desc}
}

// setEnumAttr is a set whose elements are restricted to values, compared
// without regard to case: Exchange accepts NTLM and reads it back as Ntlm, so
// the state keeps the configured case (see foldSet).
func setEnumAttr(name, param, desc string, values ...string) field {
	f := enumAttr(name, param, desc, values...)
	f.kind = setField
	return f
}

// sizeAttr is an Exchange size such as MaxSendSize, written as "<n>MB" and
// read back from "35 MB (36,700,160 bytes)". 0 means Unlimited.
func sizeAttr(name, param, desc string, validators ...validator.Int64) field {
	return field{name: name, param: param, kind: sizeField, desc: desc, validators: validators}
}

// limitAttr is an Exchange count that also accepts Unlimited (for example
// MaxRecipientEnvelopeLimit). 0 means Unlimited.
func limitAttr(name, param, desc string, validators ...validator.Int64) field {
	return field{name: name, param: param, kind: limitField, desc: desc, validators: validators}
}

// minutesAttr is an Exchange time span exposed in minutes, for the settings
// whose value is not always a whole number of days (SafetyNetHoldTime is 2
// days on a Mailbox server, 10 minutes on an Edge Transport server).
func minutesAttr(name, param, desc string, validators ...validator.Int64) field {
	return field{name: name, param: param, kind: minutesField, desc: desc, validators: validators}
}

// daysAttr is an Exchange time span (for example AgeLimitForRetention),
// written and read as a whole number of days.
func daysAttr(name, param, desc string, validators ...validator.Int64) field {
	return field{name: name, param: param, kind: daysField, desc: desc, validators: validators}
}

// enumAttr is a string restricted to values, compared without regard to case.
// The valid values are appended to the description.
// pathAttr is a folder on the server. An empty string is refused: the script
// would send $null, which turns a log off and makes Exchange log errors.
func pathAttr(name, param, desc string) field {
	f := stringAttr(name, param, desc)
	f.nonEmpty = true
	return f
}

// logAgeAttr is the maximum age of a log, in days: 0 means no age limit,
// written as 00:00:00 because the log settings refuse $null.
func logAgeAttr(name, param, desc string) field {
	f := daysAttr(name, param, desc, int64validator.Between(0, 24855))
	f.zeroTimeSpan = true
	return f
}

func enumAttr(name, param, desc string, values ...string) field {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "`" + v + "`"
	}
	desc = fmt.Sprintf("%s Valid values: %s (case-insensitive).", desc, strings.Join(quoted, ", "))
	return field{name: name, param: param, kind: enumField, desc: desc, values: values}
}

// objectSpec describes one Exchange object or organization-wide setting.
type objectSpec struct {
	typeName    string // resource name without the provider prefix
	noun        string // cmdlet noun, e.g. "RetentionPolicyTag"
	script      string // bridge script; "" means object.ps1
	singleton   bool   // organization-wide setting: Get/Set only
	adopted     bool   // named object that cannot be created or removed: Get/Set only
	edge        bool   // also available on Edge Transport servers
	edgeOnly    bool   // Edge Transport only (no RBAC there): kept out of the role group of tools/new_role_group.ps1
	listBy      string // property holding the import ID in listings, when neither Name nor Identity
	identity    string // singleton identity ("" calls Get/Set without -Identity)
	description string // first sentence of the resource documentation
	notes       string // appended to the description
	fields      []field
	// planCheck refuses a plan that Exchange would refuse or that must not be
	// applied (a change to the default GAL). It gets the configuration, plan
	// and prior state attributes (state nil on create); it never runs on a
	// destroy.
	planCheck func(config, plan, state map[string]attr.Value) diag.Diagnostics
}

func (s objectSpec) scriptName() string {
	if s.script != "" {
		return s.script
	}
	return "object.ps1"
}

func (s objectSpec) singletonID() string {
	if s.identity != "" {
		return s.identity
	}
	return "default"
}

// listQuery lists the objects by name; a organization-wide setting has one ID.
func (s objectSpec) listQuery() listQuery {
	if s.singleton {
		return listQuery{id: s.singletonID()}
	}
	if s.listBy != "" {
		return listQuery{noun: s.noun, property: s.listBy}
	}
	if s.adopted {
		// Adopted objects exist once per server: only the identity
		// ("EX01\owa (Default Web Site)") tells them apart.
		return listQuery{noun: s.noun}
	}
	return listQuery{noun: s.noun, property: "Name"}
}

func (s objectSpec) attrTypes() map[string]attr.Type {
	types_ := map[string]attr.Type{"id": types.StringType}
	if !s.singleton {
		types_["name"] = types.StringType
	}
	for _, f := range s.fields {
		types_[f.name] = f.attrType()
	}
	return types_
}

func (f field) attrType() attr.Type {
	switch f.kind {
	case boolField:
		return types.BoolType
	case int64Field, daysField, minutesField, sizeField, limitField:
		return types.Int64Type
	case listField:
		return types.ListType{ElemType: types.StringType}
	case setField:
		return types.SetType{ElemType: types.StringType}
	default:
		return types.StringType
	}
}

func (f field) schemaAttribute() schema.Attribute {
	if f.readOnly {
		return f.readOnlyAttribute()
	}
	switch f.kind {
	case boolField:
		a := optionalBool(f.desc)
		if f.forceNew {
			a.PlanModifiers = append(a.PlanModifiers, boolplanmodifier.RequiresReplaceIfConfigured())
		}
		return a
	case int64Field, daysField, minutesField, sizeField, limitField:
		a := optionalInt64(f.desc, f.validators...)
		if f.forceNew {
			a.PlanModifiers = append(a.PlanModifiers, int64planmodifier.RequiresReplaceIfConfigured())
		}
		return a
	case enumField:
		a := optionalEnum(f.desc, f.values...)
		if f.forceNew {
			a.PlanModifiers = append(a.PlanModifiers, stringplanmodifier.RequiresReplaceIfConfigured())
		}
		return a
	case listField:
		return optionalList(f.desc)
	case setField:
		a := optionalSet(f.desc)
		if len(f.values) > 0 {
			a.Validators = []validator.Set{setvalidator.ValueStringsAre(stringvalidator.OneOfCaseInsensitive(f.values...))}
		}
		return a
	default:
		a := optionalString(f.desc)
		if f.forceNew {
			a.PlanModifiers = append(a.PlanModifiers, stringplanmodifier.RequiresReplaceIfConfigured())
		}
		if f.nonEmpty {
			a.Validators = append(a.Validators, stringvalidator.LengthAtLeast(1))
		}
		return a
	}
}

// readOnlyAttribute is the Computed-only form of the attribute. It has no
// UseStateForUnknown: Exchange may change it with any write (turning Basic
// authentication on also changes InternalAuthenticationMethods), so the plan
// shows it as known after apply instead of a value apply could contradict.
func (f field) readOnlyAttribute() schema.Attribute {
	switch f.kind {
	case boolField:
		return schema.BoolAttribute{Computed: true, MarkdownDescription: f.desc}
	case int64Field, daysField, minutesField, sizeField, limitField:
		return schema.Int64Attribute{Computed: true, MarkdownDescription: f.desc}
	case listField:
		return schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: f.desc}
	case setField:
		return schema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: f.desc}
	default:
		return schema.StringAttribute{Computed: true, MarkdownDescription: f.desc}
	}
}

// objectResource is the generic resource built from an objectSpec.
type objectResource struct {
	spec   objectSpec
	client *client.Client
}

var (
	_ resource.Resource                = &objectResource{}
	_ resource.ResourceWithImportState = &objectResource{}
	_ resource.ResourceWithModifyPlan  = &objectResource{}
)

// newObjectResource returns the factory registered in the provider.
func newObjectResource(spec objectSpec) func() resource.Resource {
	return func() resource.Resource { return &objectResource{spec: spec} }
}

func (r *objectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.spec.typeName
}

func (r *objectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{}
	var desc string
	if r.spec.singleton {
		attrs["id"] = schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: fmt.Sprintf("Always `%s`.", r.singletonID()),
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
		desc = fmt.Sprintf("%s (`Set-%s`). This is a singleton: there is exactly one per organization. "+
			"Only the attributes set in the configuration are managed; the others keep their current value. "+
			"Destroying this resource removes it from Terraform state without changing Exchange.", r.spec.description, r.spec.noun)
	} else {
		attrs["id"] = schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "The object name (same as `name`).",
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
		nameDesc := "The name. Changing it creates a new object."
		if r.spec.adopted {
			// An adopted object is never created nor removed.
			nameDesc = "The name of the existing object. Changing it adopts another object and leaves this one as it is."
		}
		attrs["name"] = schema.StringAttribute{
			Required:            true,
			MarkdownDescription: nameDesc,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			// Exchange names are case-insensitive: a case-only change is not a new object.
			PlanModifiers: []planmodifier.String{caseInsensitive(), stringplanmodifier.RequiresReplace()},
		}
		desc = fmt.Sprintf("%s (`New-%s`). Attributes left out of the configuration take the Exchange default when the object "+
			"is created and are not managed afterwards.", r.spec.description, r.spec.noun)
		if r.spec.adopted {
			desc = fmt.Sprintf("%s (`Set-%s`). The object cannot be created: the resource adopts the existing one. "+
				"Only the attributes set in the configuration are managed; the others keep their current value. "+
				"Destroying this resource removes it from Terraform state without changing Exchange.", r.spec.description, r.spec.noun)
		}
	}
	if r.spec.notes != "" {
		desc += " " + r.spec.notes
	}
	for _, f := range r.spec.fields {
		attrs[f.name] = f.schemaAttribute()
	}
	resp.Schema = schema.Schema{MarkdownDescription: desc, Attributes: attrs}
}

// singletonID is the id recorded in state for a organization-wide setting.
func (r *objectResource) singletonID() string {
	return r.spec.singletonID()
}

// ModifyPlan plans unknown the settings that Exchange changes together with a
// configured one (coupledUnknown). Only updates are concerned: a create reads
// everything back anyway, and a destroy plans nothing.
func (r *objectResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || !r.spec.hasPlanAdjustments() {
		return
	}
	var plan, config types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() {
		resp.Diagnostics.Append(r.checkPlan(config.Attributes(), plan.Attributes(), nil)...)
		return
	}
	var state types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(r.checkPlan(config.Attributes(), plan.Attributes(), state.Attributes())...)
	if resp.Diagnostics.HasError() {
		return
	}
	attrs := coupledUnknown(r.spec.fields, plan.Attributes(), state.Attributes(), config.Attributes())
	attrs = changedElsewhereUnknown(r.spec.fields, attrs, state.Attributes(), config.Attributes())
	obj, diags := types.ObjectValue(r.spec.attrTypes(), attrs)
	resp.Diagnostics.Append(diags...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.Plan.Set(ctx, obj)...)
	}
}

// checkPlan runs the spec's planCheck, if any (state nil on create).
func (r *objectResource) checkPlan(config, plan, state map[string]attr.Value) diag.Diagnostics {
	if r.spec.planCheck == nil {
		return nil
	}
	return r.spec.planCheck(config, plan, state)
}

// hasPlanAdjustments reports whether ModifyPlan changes or checks the plan of
// s: coupled or changedElsewhere fields, or a planCheck.
func (s objectSpec) hasPlanAdjustments() bool {
	if s.planCheck != nil {
		return true
	}
	for _, f := range s.fields {
		if f.coupled != "" || f.changedElsewhere {
			return true
		}
	}
	return false
}

func (r *objectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := clientFromProviderData(req, resp); c != nil {
		r.client = c
	}
}

func (r *objectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	action := "Create"
	if r.spec.singleton || r.spec.adopted {
		action = "Update"
	}
	state, written, diags := r.write(ctx, action, plan, config, r.identity(plan))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	resp.Diagnostics.Append(r.recordFilters(ctx, resp.Private, written)...)
}

func (r *objectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	output, err := r.client.RunScript(ctx, r.spec.scriptName(), r.params("Get", r.identity(prior), nil))
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Failed to read %s", r.spec.typeName), err.Error())
		return
	}
	if client.IsNotFound(output) {
		resp.State.RemoveResource(ctx)
		return
	}
	recorded, diags := r.recordedFilters(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	state, diags := r.fromAPI(prior, output, recorded)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *objectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, config, prior types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state, written, diags := r.write(ctx, "Update", plan, config, r.identity(prior))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	resp.Diagnostics.Append(r.recordFilters(ctx, resp.Private, written)...)
}

// privateState is the private state of a response or request (resp.Private).
type privateState interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// recordFilters saves the filters as Exchange returned them after a write.
func (r *objectResource) recordFilters(ctx context.Context, private privateState, filters map[string]string) diag.Diagnostics {
	var diags diag.Diagnostics
	if private == nil {
		return diags
	}
	for name, value := range filters {
		raw, _ := json.Marshal(value)
		diags.Append(private.SetKey(ctx, "filter_"+name, raw)...)
	}
	return diags
}

// recordedFilters returns the filters saved by recordFilters; none after an
// import, or when the request has no private state (terraform query).
func (r *objectResource) recordedFilters(ctx context.Context, private privateState) (map[string]string, diag.Diagnostics) {
	var diags diag.Diagnostics
	recorded := map[string]string{}
	for _, f := range r.spec.fields {
		if f.kind != filterField || private == nil {
			continue
		}
		raw, d := private.GetKey(ctx, "filter_"+f.name)
		diags.Append(d...)
		var value string
		if len(raw) > 0 && json.Unmarshal(raw, &value) == nil {
			recorded[f.name] = value
		}
	}
	return recorded, diags
}

// Delete removes the object. Organization-wide settings and adopted objects
// cannot be deleted: they are only removed from Terraform state.
func (r *objectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var prior types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.spec.singleton {
		warnStateOnlyDestroy(&resp.Diagnostics, r.spec.typeName, "Organization-wide settings cannot be deleted.")
		return
	}
	if r.spec.adopted {
		warnStateOnlyDestroy(&resp.Diagnostics, r.spec.typeName, "This object cannot be deleted.")
		return
	}
	if _, err := r.client.RunScript(ctx, r.spec.scriptName(), r.params("Delete", r.identity(prior), nil)); err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Failed to delete %s", r.spec.typeName), err.Error())
	}
}

// ImportState accepts the object name. Organization-wide settings accept any ID.
func (r *objectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if r.spec.singleton {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), r.singletonID())...)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), req.ID)...)
}

// identity returns the Exchange identity of the object described by a plan or
// state ("" for a singleton called without -Identity).
func (r *objectResource) identity(o types.Object) string {
	if r.spec.singleton {
		return r.spec.identity
	}
	if id, ok := o.Attributes()["id"].(types.String); ok && !id.IsNull() && !id.IsUnknown() && id.ValueString() != "" {
		return id.ValueString()
	}
	if name, ok := o.Attributes()["name"].(types.String); ok {
		return name.ValueString()
	}
	return ""
}

// params builds the bridge parameters. values holds the cmdlet parameters to
// set; Properties lists every property the script must return.
func (r *objectResource) params(action, identity string, values map[string]any) map[string]string {
	props := make([]string, 0, len(r.spec.fields))
	for _, f := range r.spec.fields {
		props = append(props, f.readProp())
	}
	p := map[string]string{
		"Action":     action,
		"Noun":       r.spec.noun,
		"Identity":   identity,
		"Properties": encodeJSON(props),
	}
	if values != nil {
		p["Values"] = encodeJSON(values)
	}
	return p
}

// write sends the known plan values to Exchange and returns the resulting state.
// Only the attributes set in the configuration are sent: the plan also holds
// the current value of the others (UseStateForUnknown), and writing them back
// could fail (an empty address) or overwrite a change made in the meantime.
// It also returns the filters as Exchange returned them, to record.
func (r *objectResource) write(ctx context.Context, action string, plan, config types.Object, identity string) (types.Object, map[string]string, diag.Diagnostics) {
	values, diags := r.writeValues(ctx, action, plan, config)
	if diags.HasError() {
		return plan, nil, diags
	}
	output, err := r.client.RunScript(ctx, r.spec.scriptName(), r.params(action, identity, values))
	if err != nil {
		diags.AddError(fmt.Sprintf("Failed to write %s", r.spec.typeName), err.Error())
		return plan, nil, diags
	}
	// The filters just written are the ones to keep in their configured form.
	written := r.filtersOf(output)
	state, d := r.fromAPI(plan, output, written)
	diags.Append(d...)
	return state, written, diags
}

// filtersOf returns the filter fields of a bridge response.
func (r *objectResource) filtersOf(output []byte) map[string]string {
	var api map[string]any
	_ = json.Unmarshal(output, &api)
	filters := map[string]string{}
	for _, f := range r.spec.fields {
		if f.kind == filterField {
			s, _ := api[f.readProp()].(string)
			filters[f.name] = s
		}
	}
	return filters
}

// writeValues returns the cmdlet parameters to send: the configured, known
// values of the writable attributes, in the form Exchange parses.
func (r *objectResource) writeValues(ctx context.Context, action string, plan, config types.Object) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	values := map[string]any{}
	attrs, configured := plan.Attributes(), config.Attributes()
	for _, f := range r.spec.fields {
		v := attrs[f.name]
		if f.readOnly {
			continue // shown, never set
		}
		if c := configured[f.name]; c == nil || c.IsNull() {
			continue // not in the configuration: not managed
		}
		if v == nil || v.IsNull() || v.IsUnknown() {
			continue // not configured: Exchange keeps its current value
		}
		if f.forceNew && action == "Update" {
			continue // a change replaces the object: Set-<noun> has no such parameter
		}
		if f.kind == daysField {
			// Exchange time spans are written as d.hh:mm:ss; 0 (no limit) as null.
			if days := v.(types.Int64).ValueInt64(); days > 0 {
				values[f.param] = fmt.Sprintf("%d.00:00:00", days)
			} else if f.zeroTimeSpan {
				values[f.param] = "00:00:00"
			} else {
				values[f.param] = nil
			}
			continue
		}
		if f.kind == minutesField {
			// Written as d.hh:mm:ss, the format Exchange parses into a time span.
			m := v.(types.Int64).ValueInt64()
			values[f.param] = fmt.Sprintf("%d.%02d:%02d:00", m/1440, m%1440/60, m%60)
			continue
		}
		if f.kind == sizeField || f.kind == limitField {
			// 0 stands for Unlimited, the value Exchange shows for no limit.
			n := v.(types.Int64).ValueInt64()
			switch {
			case n == 0:
				values[f.param] = "Unlimited"
			case f.kind == sizeField:
				values[f.param] = fmt.Sprintf("%dMB", n)
			default:
				// A string, like the sizes: Exchange parses it into Unlimited<int>.
				values[f.param] = strconv.FormatInt(n, 10)
			}
			continue
		}
		switch tv := v.(type) {
		case types.Bool:
			values[f.param] = tv.ValueBool()
		case types.Int64:
			values[f.param] = tv.ValueInt64()
		case types.String:
			values[f.param] = tv.ValueString()
		case types.List:
			items := []string{}
			diags.Append(tv.ElementsAs(ctx, &items, false)...)
			values[f.param] = items
		case types.Set:
			items := []string{}
			diags.Append(tv.ElementsAs(ctx, &items, false)...)
			values[f.param] = items
		}
	}
	return values, diags
}

// fromAPI builds the state from the JSON object returned by the bridge. prior
// is the plan or previous state: it supplies the name and keeps the configured
// case of enum and caseless values, and the configured text of the filters
// that Exchange returns as recorded.
func (r *objectResource) fromAPI(prior types.Object, output []byte, recorded map[string]string) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	var api map[string]any
	if err := json.Unmarshal(output, &api); err != nil {
		diags.AddError("Failed to parse PowerShell response", err.Error())
		return prior, diags
	}
	priorAttrs := prior.Attributes()
	values := map[string]attr.Value{}

	if r.spec.singleton {
		values["id"] = types.StringValue(r.singletonID())
	} else {
		priorName, _ := priorAttrs["name"].(types.String)
		name := priorName
		if apiName, _ := api["Name"].(string); apiName != "" {
			name = foldString(priorName, apiName)
		}
		values["id"] = name
		values["name"] = name
	}

	for _, f := range r.spec.fields {
		raw := api[f.readProp()]
		switch f.kind {
		case boolField:
			b, _ := raw.(bool)
			values[f.name] = types.BoolValue(b)
		case int64Field:
			n, _ := raw.(float64)
			values[f.name] = types.Int64Value(int64(n))
		case daysField:
			days := timeSpanDays(raw)
			// A log age under a day is still a limit: 0 would mean none.
			if days == 0 && f.zeroTimeSpan && timeSpanMinutes(raw) > 0 {
				days = 1
			}
			values[f.name] = types.Int64Value(days)
		case minutesField:
			values[f.name] = types.Int64Value(timeSpanMinutes(raw))
		case sizeField:
			values[f.name] = types.Int64Value(sizeMegabytes(raw))
		case limitField:
			values[f.name] = types.Int64Value(unlimitedCount(raw))
		case listField:
			values[f.name] = listValue(toStrings(raw))
		case setField:
			values[f.name] = setValue(toStrings(raw))
			if f.reference {
				priorSet, _ := priorAttrs[f.name].(types.Set)
				values[f.name] = foldReferenceSet(priorSet, toStrings(raw))
			}
			if len(f.values) > 0 { // enum set: keep the configured case
				priorSet, _ := priorAttrs[f.name].(types.Set)
				values[f.name] = foldSet(priorSet, setValue(toStrings(raw)))
			}
		case enumField:
			s, _ := raw.(string)
			priorValue, _ := priorAttrs[f.name].(types.String)
			values[f.name] = foldString(priorValue, s)
		case filterField:
			s, _ := raw.(string)
			priorValue, _ := priorAttrs[f.name].(types.String)
			values[f.name] = types.StringValue(s)
			if last, ok := recorded[f.name]; ok && last == s && known(priorValue) && priorValue.ValueString() != "" {
				values[f.name] = priorValue
			}
		default:
			s, _ := raw.(string)
			values[f.name] = types.StringValue(s)
			if f.caseless || f.reference {
				priorValue, _ := priorAttrs[f.name].(types.String)
				values[f.name] = foldString(priorValue, s)
				if f.reference && known(priorValue) && sameReference(priorValue.ValueString(), s) {
					values[f.name] = priorValue
				}
			}
		}
	}
	obj, d := types.ObjectValue(r.spec.attrTypes(), values)
	diags.Append(d...)
	return obj, diags
}

// timeSpanDays converts an Exchange time span ("30.00:00:00", "Unlimited") or
// a number of days to whole days. Unlimited is 0.
func timeSpanDays(raw any) int64 {
	switch v := raw.(type) {
	case float64:
		return int64(v)
	case string:
		if days, _, ok := strings.Cut(v, "."); ok {
			n, err := strconv.ParseInt(days, 10, 64)
			if err == nil {
				return n
			}
		}
	}
	return 0
}

// timeSpanMinutes converts an Exchange time span ("2.00:00:00", "00:10:00",
// "1.12:30:15.5000000") to whole minutes; seconds are dropped. Unlimited is 0.
func timeSpanMinutes(raw any) int64 {
	s, ok := raw.(string)
	if !ok {
		return 0
	}
	var days int64
	if d, rest, found := strings.Cut(s, "."); found && !strings.Contains(d, ":") {
		n, err := strconv.ParseInt(d, 10, 64)
		if err != nil {
			return 0
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 {
		return 0
	}
	hours, errH := strconv.ParseInt(parts[0], 10, 64)
	minutes, errM := strconv.ParseInt(parts[1], 10, 64)
	if errH != nil || errM != nil {
		return 0
	}
	return days*1440 + hours*60 + minutes
}

// sizeMegabytes converts an Exchange size to whole megabytes. Exchange returns
// sizes as "35 MB (36,700,160 bytes)", with digit separators that depend on
// the server culture, so only the digits of the byte count are kept.
// Unlimited is 0.
func sizeMegabytes(raw any) int64 {
	switch v := raw.(type) {
	case float64:
		return int64(v) >> 20
	case string:
		if strings.EqualFold(v, "Unlimited") {
			return 0
		}
		if open := strings.LastIndex(v, "("); open >= 0 && strings.HasSuffix(v, "bytes)") {
			var bytes int64
			for _, c := range v[open:] {
				if c >= '0' && c <= '9' {
					bytes = bytes*10 + int64(c-'0')
				}
			}
			return bytes >> 20
		}
		// "35 MB" or "35MB": the number and its unit.
		number := strings.TrimSpace(strings.TrimRightFunc(v, func(c rune) bool { return c < '0' || c > '9' }))
		unit := strings.ToUpper(strings.TrimSpace(v[len(number):]))
		n, err := strconv.ParseInt(number, 10, 64)
		if err != nil {
			return 0
		}
		switch unit {
		case "KB":
			return n >> 10
		case "MB":
			return n
		case "GB":
			return n << 10
		case "TB":
			return n << 20
		default: // bytes
			return n >> 20
		}
	}
	return 0
}

// unlimitedCount converts an Exchange count that accepts Unlimited ("500",
// 500 or "Unlimited") to a number. Unlimited is 0.
func unlimitedCount(raw any) int64 {
	switch v := raw.(type) {
	case float64:
		return int64(v)
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err == nil {
			return n
		}
	}
	return 0
}

// toStrings converts a JSON array (or a single value) to strings. PowerShell
// can unwrap a one-element array to its value and an empty array to "", so
// both are accepted.
func toStrings(raw any) []string {
	switch v := raw.(type) {
	case nil:
		return []string{}
	case string:
		if v == "" {
			return []string{}
		}
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return []string{fmt.Sprint(v)}
	}
}

// encodeJSON encodes a value as base64(JSON) for the bridge, so it survives
// the trip through the PowerShell host unchanged.
func encodeJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		// Only maps, slices and scalars are encoded here: this cannot fail.
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// warnStateOnlyDestroy tells the user that destroying the resource removed it
// from the Terraform state only: the object and its settings stay as they are.
func warnStateOnlyDestroy(diags *diag.Diagnostics, typeName, reason string) {
	diags.AddWarning(
		fmt.Sprintf("msexchangeserver_%s was only removed from the Terraform state", typeName),
		reason+" Destroying the resource only removes it from the Terraform state: its settings keep their current values. To undo a change made with Terraform, set the previous value and apply before destroying.",
	)
}

// sameReference reports whether a configured reference ("\Sites\paris") names
// the object Exchange returns by name ("Paris"): its last part, without regard
// to case.
func sameReference(configured, api string) bool {
	parts := strings.FieldsFunc(configured, func(r rune) bool { return r == '\\' })
	return len(parts) > 0 && strings.EqualFold(parts[len(parts)-1], api)
}

// foldReferenceSet is foldSet for references: each name Exchange returns keeps
// the configured spelling of the element that names it.
func foldReferenceSet(prior types.Set, api []string) types.Set {
	elems := make([]attr.Value, 0, len(api))
	for _, a := range api {
		v := types.StringValue(a)
		if known(prior) {
			for _, p := range prior.Elements() {
				if ps, ok := p.(types.String); ok && known(ps) && sameReference(ps.ValueString(), a) {
					v = ps
					break
				}
			}
		}
		elems = append(elems, v)
	}
	return types.SetValueMust(types.StringType, elems)
}
