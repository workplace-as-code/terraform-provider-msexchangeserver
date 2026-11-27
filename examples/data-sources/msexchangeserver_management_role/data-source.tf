data "msexchangeserver_management_role" "mail_recipients" {
  name = "Mail Recipients"
}

output "mail_recipients_cmdlets" {
  description = "Cmdlets of the built-in role, to choose the ones a custom role keeps."
  value       = data.msexchangeserver_management_role.mail_recipients.cmdlets
}
