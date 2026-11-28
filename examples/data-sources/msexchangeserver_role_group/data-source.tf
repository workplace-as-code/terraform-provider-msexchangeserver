data "msexchangeserver_role_group" "organization_management" {
  name = "Organization Management"
}

output "organization_management_description" {
  description = "Description of the built-in role group."
  value       = data.msexchangeserver_role_group.organization_management.description
}
