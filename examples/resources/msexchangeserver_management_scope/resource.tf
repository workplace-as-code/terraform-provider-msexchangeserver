# The recipients of the Paris office, in the Paris organizational unit.
resource "msexchangeserver_management_scope" "paris_recipients" {
  name                         = "Paris recipients"
  recipient_restriction_filter = "Office -eq 'Paris'"
  recipient_root               = "contoso.com/Paris"
}

# The servers whose name starts with EXPAR.
resource "msexchangeserver_management_scope" "paris_servers" {
  name                      = "Paris servers"
  server_restriction_filter = "Name -like 'EXPAR*'"
}
