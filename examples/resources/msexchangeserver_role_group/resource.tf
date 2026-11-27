# Roles and scopes come from role assignments, members from your identity management.
resource "msexchangeserver_role_group" "paris_helpdesk" {
  name        = "Paris Helpdesk"
  description = "Help desk of the Paris office."
}
