# End users of the Paris office can change their contact information and their own options.
resource "msexchangeserver_role_assignment_policy" "paris_users" {
  name        = "Paris users"
  description = "What the users of the Paris office change on their mailbox"
  roles       = ["MyBaseOptions", "MyContactInformation"]
}
