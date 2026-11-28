# The help desk of the Paris office changes the recipients of the Paris scope. Refer to the
# role, role group and scope resources instead of their names when the same configuration
# creates them: Terraform then creates them first and deletes the assignment before them.
resource "msexchangeserver_management_role_assignment" "paris_helpdesk" {
  name                         = "Paris Phones"
  role                         = "Paris Recipients Read"
  role_group                   = "Paris Helpdesk"
  custom_recipient_write_scope = "Paris recipients"
}

# A built-in role limited to the Paris servers.
resource "msexchangeserver_management_role_assignment" "paris_databases" {
  role                      = "Databases"
  role_group                = "Paris Helpdesk"
  custom_config_write_scope = "Paris servers"
}
