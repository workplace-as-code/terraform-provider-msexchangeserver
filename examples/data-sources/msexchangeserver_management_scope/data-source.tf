data "msexchangeserver_management_scope" "paris" {
  name = "Paris recipients"
}

output "paris_filter" {
  description = "Filter of the scope, as Exchange returns it."
  value       = data.msexchangeserver_management_scope.paris.recipient_restriction_filter
}
