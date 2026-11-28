package resources

import (
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// registration pairs a resource with the query that lists its objects.
type registration struct {
	newResource func() resource.Resource
	list        listQuery
	edge        bool // also available on Edge Transport servers (role = "Edge")
}

// registrations returns every resource of the provider. A new resource is
// added here (generic resources are added to objectSpecs instead).
func registrations() []registration {
	regs := []registration{
		// Edge Transport servers have their own transport rules, and keep a
		// copy of the accepted and remote domains (synchronized by EdgeSync
		// when the server is subscribed).
		{NewTransportRuleResource, listQuery{noun: "TransportRule"}, true},
		{NewRemoteDomainResource, listQuery{noun: "RemoteDomain"}, true},
		{NewAcceptedDomainResource, listQuery{noun: "AcceptedDomain"}, true},
		{NewOwaMailboxPolicyResource, listQuery{noun: "OwaMailboxPolicy"}, false},
		{NewOrganizationConfigResource, listQuery{id: "organization"}, false},
		{NewEmailAddressPolicyResource, listQuery{noun: "EmailAddressPolicy"}, false},
		{NewMobileDeviceMailboxPolicyResource, listQuery{noun: "MobileDeviceMailboxPolicy"}, false},
		{NewRetentionPolicyResource, listQuery{noun: "RetentionPolicy"}, false},
		// A device access rule has no name of its own: Exchange names it
		// "<query string> (<characteristic>)", its import ID.
		{NewActiveSyncDeviceAccessRuleResource, listQuery{noun: "ActiveSyncDeviceAccessRule", property: "Name"}, false},
		// The certificates of the server the provider is connected to.
		{NewExchangeCertificateResource, listQuery{noun: "ExchangeCertificate"}, false},
		{NewExchangeCertificateServicesResource, listQuery{noun: "ExchangeCertificate"}, false},
		// Custom roles only: list.ps1 leaves the built-in roles out.
		{NewManagementRoleResource, listQuery{noun: "ManagementRole", property: "Name"}, false},
		// Regular assignments of custom role groups only.
		{NewManagementRoleAssignmentResource, listQuery{noun: "ManagementRoleAssignment", property: "Name"}, false},
		// Custom policies only: the built-in default policy is read with the data source.
		{NewRoleAssignmentPolicyResource, listQuery{noun: "RoleAssignmentPolicy", property: "Name"}, false},
	}
	for _, spec := range objectSpecs {
		regs = append(regs, registration{newObjectResource(spec), spec.listQuery(), spec.edge || spec.edgeOnly})
	}
	return regs
}

// Resources returns the resources registered in the provider, with their identity.
func Resources() []func() resource.Resource {
	regs := registrations()
	out := make([]func() resource.Resource, 0, len(regs))
	for _, reg := range regs {
		out = append(out, withIdentity(reg.newResource, reg.edge))
	}
	return out
}

// ListResources returns the list resource of every resource, for terraform query.
func ListResources() []func() list.ListResource {
	regs := registrations()
	out := make([]func() list.ListResource, 0, len(regs))
	for _, reg := range regs {
		out = append(out, newListResource(reg.newResource, reg.list))
	}
	return out
}
