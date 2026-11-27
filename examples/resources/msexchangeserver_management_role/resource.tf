# A role that keeps part of the cmdlets of a built-in role, and part of their parameters.
resource "msexchangeserver_management_role" "paris_recipients_read" {
  name        = "Paris Recipients Read"
  parent      = "Mail Recipients"
  description = "Read-only view of recipients."
  cmdlets     = ["Get-Recipient", "Get-User"]
  cmdlet_parameters = {
    "Get-User" = ["Identity", "ResultSize"]
  }
}
