data "msexchangeserver_role_assignment_policy" "default" {
  name = "Default Role Assignment Policy"
}

output "default_policy_roles" {
  description = "End-user roles of the built-in policy."
  value       = data.msexchangeserver_role_assignment_policy.default.roles
}
