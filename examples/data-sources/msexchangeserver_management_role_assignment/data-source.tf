data "msexchangeserver_management_role_assignment" "paris" {
  name = "Paris Phones"
}

output "paris_scope" {
  description = "Recipient scope of the assignment."
  value       = data.msexchangeserver_management_role_assignment.paris.custom_recipient_write_scope
}
