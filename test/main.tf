terraform {
  required_providers {
    msexchangeserver = {
      source = "workplace-as-code/msexchangeserver"
    }
  }
}

# Connection settings come from the EXCHANGE_* environment variables set by
# test/run.ps1: EXCHANGE_SERVER, EXCHANGE_USERNAME and EXCHANGE_PASSWORD.
provider "msexchangeserver" {}

variable "default_domain" {
  description = "An existing accepted domain of the organization, read by the data source. Set by run.ps1."
  type        = string
}

variable "exchange_server" {
  description = "The Exchange server of the test, whose virtual directories are adopted. Set by run.ps1."
  type        = string
}

variable "test_domain" {
  description = "DNS name of the Active Directory domain of the tested server, for the recipient root of a scope. Set by run.ps1."
  type        = string
}

variable "builtin_assignment" {
  description = "Name of a regular role assignment of the Organization Management role group, read by a data source. Set by run.ps1."
  type        = string
}

variable "test_database" {
  description = "A mailbox database of the tested server, adopted by the test. Set by run.ps1."
  type        = string
}

variable "test_database_retention_days" {
  description = "Deleted item retention of test_database before the test, restored at the end. Set by run.ps1."
  type        = number
}

variable "test_remote_mailbox" {
  description = "Identity of an existing remote mailbox, read by the data source. Set by run.ps1; empty skips it."
  type        = string
  default     = ""
}

variable "test_certificate" {
  description = "Thumbprint of the test certificate in test_pfx_base64. Set by run.ps1."
  type        = string
}

variable "test_pfx_base64" {
  description = "The test certificate as a PFX file in base64. Set by run.ps1, never stored."
  type        = string
  sensitive   = true
  ephemeral   = true
}

variable "test_pfx_password" {
  description = "The password of test_pfx_base64. Set by run.ps1, never stored."
  type        = string
  sensitive   = true
  ephemeral   = true
}

variable "original_certificate" {
  description = "Thumbprint of the certificate enabled for POP and IMAP before the test. Set by run.ps1."
  type        = string
}

variable "original_iis_certificate" {
  description = "Thumbprint of the certificate enabled for IIS (HTTPS) before the test. Set by run.ps1."
  type        = string
}

variable "original_smtp_certificate" {
  description = "Thumbprint of the default SMTP certificate before the test. Set by run.ps1."
  type        = string
}

variable "oab_basic_authentication" {
  description = "Set by run.ps1: the opposite of the original value for the update, the original to restore. null leaves it unmanaged."
  type        = bool
  default     = null
}

variable "oa_internal_client_authentication_method" {
  description = "Set by run.ps1 like oab_basic_authentication, for Outlook Anywhere."
  type        = string
  default     = null
}

variable "original_default_oab" {
  description = "The default offline address book before the test, made the default again by the restore. Set by run.ps1."
  type        = string
}

variable "texts" {
  description = <<-EOT
    Set by run.ps1: the default authentication policy and the ActiveSync quarantine text of the update, or the
    originals to restore. An empty map leaves them unmanaged.
  EOT
  type        = map(string)
  default     = {}
}

variable "settings" {
  description = <<-EOT
    Set by run.ps1: the log, POP3, IMAP4 and audit settings of the update (each original value plus one) or
    the originals to restore. An empty map leaves them unmanaged.
  EOT
  type        = map(number)
  default     = {}
}

variable "restore" {
  description = "Set to true by run.ps1 to give IIS, POP, IMAP and the default SMTP certificate back to the original certificates."
  type        = bool
  default     = false
}

variable "phase" {
  description = "Set to \"update\" by run.ps1 to change one or more attributes of every resource in place."
  type        = string
  default     = "create"

  validation {
    condition     = contains(["create", "update"], var.phase)
    error_message = "phase must be \"create\" or \"update\"."
  }
}

locals {
  updated = var.phase == "update"
  # Short name of the tested server, as Exchange shows it in identities.
  server_name = upper(split(".", var.exchange_server)[0])
  comment     = local.updated ? "[TF-CI-TEST] updated" : "[TF-CI-TEST] created"
}

# ---------------------------------------------------------------------------
# Data sources
# ---------------------------------------------------------------------------

data "msexchangeserver_accepted_domain" "default" {
  name = var.default_domain
}

data "msexchangeserver_accepted_domains" "all" {}

data "msexchangeserver_organization_config" "org" {}

data "msexchangeserver_remote_mailbox" "test" {
  count    = var.test_remote_mailbox != "" ? 1 : 0
  identity = var.test_remote_mailbox

  lifecycle {
    postcondition {
      condition     = self.recipient_type_details != "" && self.remote_routing_address != ""
      error_message = "The remote mailbox was read without its type or remote routing address."
    }
  }
}

# ---------------------------------------------------------------------------
# Organization-wide objects: imported, never modified. run.ps1 removes them
# from state before the destroy.
# ---------------------------------------------------------------------------

import {
  to = msexchangeserver_organization_config.this
  id = "organization"
}

# The update makes the test authentication policy the organization default;
# run.ps1 puts the original back before the policy is destroyed.
resource "msexchangeserver_organization_config" "this" {
  default_authentication_policy = lookup(var.texts, "default_authentication_policy", null)
}

import {
  to = msexchangeserver_transport_config.this
  id = "default"
}

resource "msexchangeserver_transport_config" "this" {}

# ---------------------------------------------------------------------------
# Mail flow
# ---------------------------------------------------------------------------

# Exchange Server creates and removes accepted domains. tf-ci-test.example is
# a reserved name: no mail is ever delivered to it.
resource "msexchangeserver_accepted_domain" "test" {
  name        = "TF-CI-AcceptedDomain"
  domain_name = "tf-ci-test.example"
  domain_type = local.updated ? "InternalRelay" : "Authoritative"
}

resource "msexchangeserver_remote_domain" "test" {
  name        = "TF-CI-Domain"
  domain_name = "tf-ci-remote.example"

  auto_reply_enabled            = false
  auto_forward_enabled          = local.updated
  trusted_mail_inbound_enabled  = false
  trusted_mail_outbound_enabled = false
  allowed_oof_type              = "None"
}

# Disabled: the rule never acts on mail.
resource "msexchangeserver_transport_rule" "test" {
  name    = "TF-CI-Rule"
  enabled = false

  subject_contains = local.updated ? ["[TF-CI-TEST]", "[TF-CI-UPDATED]"] : ["[TF-CI-TEST]"]
  action           = "Reject"
  reject_message   = local.comment
}

# ---------------------------------------------------------------------------
# Clients and devices
# ---------------------------------------------------------------------------

resource "msexchangeserver_owa_mailbox_policy" "test" {
  name = "TF-CI-OWA"

  attachments_enabled     = true
  rules_enabled           = true
  signatures_enabled      = true
  theme_selection_enabled = local.updated
  blocked_file_types      = local.updated ? ["exe", "bat", "ps1", "vbs"] : ["exe", "bat", "ps1"]
}

resource "msexchangeserver_mobile_device_mailbox_policy" "test" {
  name                = "TF-CI-Mobile"
  password_enabled    = true
  min_password_length = local.updated ? 8 : 6
  allow_camera        = !local.updated
}

# ---------------------------------------------------------------------------
# Organization
# ---------------------------------------------------------------------------

# The filter matches no recipient (no mailbox has this department), so
# apply_to_recipients runs Update-EmailAddressPolicy without changing anyone.
resource "msexchangeserver_email_address_policy" "test" {
  name                            = "TF-CI-AddressPolicy"
  enabled_email_address_templates = ["SMTP:%m@${msexchangeserver_accepted_domain.test.domain_name}"]
  included_recipients             = "MailboxUsers"
  conditional_department          = local.updated ? "TF-CI-Updated" : "TF-CI-None"
  priority                        = 1
  apply_to_recipients             = true
}

resource "msexchangeserver_retention_policy_tag" "test" {
  name                    = "TF-CI-RetentionTag"
  type                    = "Personal"
  age_limit_for_retention = local.updated ? 60 : 30
  retention_action        = "DeleteAndAllowRecovery"
  comment                 = local.comment
}

resource "msexchangeserver_retention_policy" "test" {
  name                       = "TF-CI-Retention"
  retention_policy_tag_links = local.updated ? [msexchangeserver_retention_policy_tag.test.name] : []
}

# ---------------------------------------------------------------------------
# Outputs
# ---------------------------------------------------------------------------

output "default_domain" {
  description = "Domain name read by the accepted domain data source."
  value       = data.msexchangeserver_accepted_domain.default.domain_name
}

# The data source has no dependency on the test objects, so it may be read
# before or after tf-ci-test.example is created: leave the test domain out, or
# the drift check sees the output change.
output "accepted_domains" {
  description = "Accepted domains of the organization, without the test domain."
  value       = [for d in data.msexchangeserver_accepted_domains.all.domains : d.domain_name if !startswith(d.domain_name, "tf-ci-")]
}

# ---------------------------------------------------------------------------
# Per-server objects, adopted and never created or removed. Only the external
# URL of the OAB virtual directory changes (update phase); run.ps1 clears it
# again before the destroy.
# ---------------------------------------------------------------------------

resource "msexchangeserver_owa_virtual_directory" "test" {
  name = var.exchange_server
}

resource "msexchangeserver_ecp_virtual_directory" "test" {
  name = var.exchange_server
}

resource "msexchangeserver_web_services_virtual_directory" "test" {
  name = var.exchange_server
}

resource "msexchangeserver_activesync_virtual_directory" "test" {
  name = var.exchange_server
}

# The update changes one authentication setting of the OAB and of Outlook
# Anywhere, never one that would cut clients off (OWA/ECP forms or Basic) or
# the provider itself (/PowerShell/); run.ps1 restores the original values.
resource "msexchangeserver_oab_virtual_directory" "test" {
  name                 = var.exchange_server
  external_url         = local.updated ? "https://tf-ci.invalid/OAB" : ""
  basic_authentication = var.oab_basic_authentication
}

resource "msexchangeserver_outlook_anywhere" "test" {
  name                                  = var.exchange_server
  internal_client_authentication_method = var.oa_internal_client_authentication_method
}

resource "msexchangeserver_mapi_virtual_directory" "test" {
  name = var.exchange_server
}

resource "msexchangeserver_client_access_service" "test" {
  name = var.exchange_server
}

# The update phase changes the deleted item retention by one day; run.ps1 puts
# the original value back before the destroy.
resource "msexchangeserver_mailbox_database" "test" {
  name = var.test_database
  deleted_item_retention_days = local.updated ? (
    var.test_database_retention_days >= 30 ? var.test_database_retention_days - 1 : var.test_database_retention_days + 1
  ) : var.test_database_retention_days
}

# Log, POP3 and IMAP4 settings of the tested server, and the administrator
# audit log: run.ps1 raises one value of each by one in the update phase (no
# log or audit entry is removed) and restores the originals.
resource "msexchangeserver_transport_service" "test" {
  name                          = var.exchange_server
  connectivity_log_max_age_days = lookup(var.settings, "transport_service", null)
}

resource "msexchangeserver_frontend_transport_service" "test" {
  name                          = var.exchange_server
  connectivity_log_max_age_days = lookup(var.settings, "frontend_transport_service", null)
}

resource "msexchangeserver_pop_settings" "test" {
  name                     = var.exchange_server
  max_connections_per_user = lookup(var.settings, "pop_settings", null)
}

resource "msexchangeserver_imap_settings" "test" {
  name                     = var.exchange_server
  max_connections_per_user = lookup(var.settings, "imap_settings", null)
}

import {
  to = msexchangeserver_admin_audit_log_config.this
  id = "default"
}

resource "msexchangeserver_admin_audit_log_config" "this" {
  admin_audit_log_age_limit_days = lookup(var.settings, "admin_audit_log_config", null)
}

# Journal rule, created disabled: it never journals a message.
resource "msexchangeserver_journal_rule" "test" {
  name                  = "TF-CI-Journal"
  journal_email_address = "journal@tf-ci-test.example"
  recipient             = ""
  scope                 = local.updated ? "External" : "Global"
  enabled               = false
}

# ActiveSync: a rule for a device model that does not exist, and the
# organization settings, imported; run.ps1 restores their quarantine text.
resource "msexchangeserver_activesync_device_access_rule" "test" {
  query_string   = "TF-CI-Device"
  characteristic = "DeviceModel"
  access_level   = local.updated ? "Quarantine" : "Block"
}

import {
  to = msexchangeserver_activesync_organization_settings.this
  id = "default"
}

resource "msexchangeserver_activesync_organization_settings" "this" {
  user_mail_insert = lookup(var.texts, "activesync_user_mail_insert", null)
}

# Authentication policy assigned to nobody; the update also makes it the
# organization default (see organization_config above). It blocks only Basic
# authentication for POP3, then IMAP4.
resource "msexchangeserver_authentication_policy" "test" {
  name                   = "TF-CI-AuthPolicy"
  block_legacy_auth_pop  = true
  block_legacy_auth_imap = local.updated
}

# ---------------------------------------------------------------------------
# Address books: lists of test recipients only (CustomAttribute15 TF-CI, which
# no recipient has). The update switches the OAB from web distribution to the
# server's OAB virtual directory and makes it the default; the restore makes
# the original default OAB the default again. The default GAL is imported
# without change (any change is refused at plan time).
# ---------------------------------------------------------------------------

resource "msexchangeserver_address_list" "test" {
  name             = "TF-CI-AL"
  display_name     = local.updated ? "TF-CI-AL updated" : "TF-CI-AL"
  recipient_filter = local.updated ? "CustomAttribute15 -eq 'TF-CI' -and RecipientType -eq 'UserMailbox'" : "CustomAttribute15 -eq 'TF-CI'"
}

resource "msexchangeserver_address_list" "child" {
  name             = "TF-CI-AL-Child"
  container        = msexchangeserver_address_list.test.name
  recipient_filter = "CustomAttribute15 -eq 'TF-CI-Child'"
}

resource "msexchangeserver_address_list" "rooms" {
  name             = "TF-CI-Rooms"
  recipient_filter = "CustomAttribute15 -eq 'TF-CI' -and RecipientDisplayType -eq 'ConferenceRoomMailbox'"
}

resource "msexchangeserver_global_address_list" "test" {
  name             = "TF-CI-GAL"
  recipient_filter = local.updated ? "CustomAttribute15 -eq 'TF-CI' -or CustomAttribute15 -eq 'TF-CI-Child'" : "CustomAttribute15 -eq 'TF-CI'"
}

resource "msexchangeserver_offline_address_book" "test" {
  name                            = "TF-CI-OAB"
  address_lists                   = [msexchangeserver_global_address_list.test.name]
  global_web_distribution_enabled = !local.updated
  virtual_directories             = local.updated ? ["${local.server_name}\\OAB (Default Web Site)"] : null
  is_default                      = local.updated ? true : null
}

resource "msexchangeserver_address_book_policy" "test" {
  name                 = "TF-CI-ABP"
  global_address_list  = msexchangeserver_global_address_list.test.name
  offline_address_book = msexchangeserver_offline_address_book.test.name
  room_list            = msexchangeserver_address_list.rooms.name
  address_lists        = local.updated ? [msexchangeserver_address_list.test.name, msexchangeserver_address_list.child.name] : [msexchangeserver_address_list.test.name]
}

import {
  to = msexchangeserver_global_address_list.default
  id = "Default Global Address List"
}

resource "msexchangeserver_global_address_list" "default" {
  name = "Default Global Address List"
}

import {
  to = msexchangeserver_offline_address_book.original
  id = var.original_default_oab
}

resource "msexchangeserver_offline_address_book" "original" {
  name       = var.original_default_oab
  is_default = var.restore ? true : null
}

# ---------------------------------------------------------------------------
# Exchange RBAC: one management scope per family (so that each filter changes)
# and a custom role group. The recipient root moves between two containers that
# exist in every domain. The scopes and the group are used by the role
# assignments of the next sections; built-in role groups are only read, by the
# data sources.
# ---------------------------------------------------------------------------

resource "msexchangeserver_management_scope" "recipients" {
  name                         = "TF-CI-Scope-Recipients"
  recipient_restriction_filter = local.updated ? "CustomAttribute15 -eq 'TF-CI' -and Department -eq 'TF-CI'" : "CustomAttribute15 -eq 'TF-CI'"
  recipient_root               = local.updated ? "${var.test_domain}/Computers" : "${var.test_domain}/Users"
}

resource "msexchangeserver_management_scope" "servers" {
  name                      = "TF-CI-Scope-Servers"
  server_restriction_filter = local.updated ? "Name -eq '${local.server_name}' -or Name -like 'TF-CI-None*'" : "Name -eq '${local.server_name}'"
}

resource "msexchangeserver_management_scope" "databases" {
  name                        = "TF-CI-Scope-Databases"
  database_restriction_filter = local.updated ? "Name -like 'TF-CI*' -or Name -like 'TF-CI-Other*'" : "Name -like 'TF-CI*'"
}

resource "msexchangeserver_role_group" "test" {
  name         = "TF-CI-RoleGroup"
  display_name = local.updated ? "TF-CI RoleGroup updated" : "TF-CI RoleGroup"
  description  = local.updated ? "[TF-CI-TEST] updated" : "[TF-CI-TEST] created"
}

# A custom role derived from a role the CI account has a delegating assignment of
# (see tools/new_role_group.ps1 -DelegatingRoles). The update phase keeps one more
# cmdlet and restricts the parameters of another. The description is only written
# at creation (Exchange has no Set-ManagementRole), so it never changes.
resource "msexchangeserver_management_role" "test" {
  name        = "TF-CI-Role"
  parent      = "Mail Recipients"
  description = "[TF-CI-TEST] role"
  cmdlets     = local.updated ? ["Get-Recipient", "Get-User"] : ["Get-Recipient"]
  cmdlet_parameters = {
    "Get-Recipient" = local.updated ? ["Identity", "ResultSize"] : ["Identity", "ResultSize", "Anr"]
  }
}

# Two exclusive scopes, whose filters match nothing in the organization: an
# exclusive scope is attached to the assignments below, and must never lock the
# CI account or the administrators out of a real recipient or server.
resource "msexchangeserver_management_scope" "recipients_exclusive" {
  name                         = "TF-CI-Scope-RecipientsExclusive"
  recipient_restriction_filter = "CustomAttribute14 -eq 'TF-CI'"
  exclusive                    = true
}

resource "msexchangeserver_management_scope" "servers_exclusive" {
  name                      = "TF-CI-Scope-ServersExclusive"
  server_restriction_filter = "Name -like 'TF-CI-Exclusive*'"
  exclusive                 = true
}

# Role assignments of the test role group. The update phase swaps the kind of
# scope of each one, which changes both attributes in place, and disables the
# first one. The roles are the ones the CI account has a delegating assignment
# of (tools/new_role_group.ps1 -DelegatingRoles) or made itself.
resource "msexchangeserver_management_role_assignment" "recipients" {
  name       = "TF-CI-Assign-Recipients"
  role       = msexchangeserver_management_role.test.name
  role_group = msexchangeserver_role_group.test.name

  custom_recipient_write_scope        = local.updated ? null : msexchangeserver_management_scope.recipients.name
  recipient_organizational_unit_scope = local.updated ? "${var.test_domain}/Users" : null
  enabled                             = local.updated ? false : true
}

resource "msexchangeserver_management_role_assignment" "config" {
  name       = "TF-CI-Assign-Config"
  role       = "Databases"
  role_group = msexchangeserver_role_group.test.name

  custom_config_write_scope    = local.updated ? null : msexchangeserver_management_scope.servers.name
  exclusive_config_write_scope = local.updated ? msexchangeserver_management_scope.servers_exclusive.name : null
}

resource "msexchangeserver_management_role_assignment" "exclusive" {
  name       = "TF-CI-Assign-Exclusive"
  role       = "Mail Recipients"
  role_group = msexchangeserver_role_group.test.name

  exclusive_recipient_write_scope = local.updated ? null : msexchangeserver_management_scope.recipients_exclusive.name
  recipient_relative_write_scope  = local.updated ? "Organization" : null
}

# A role assignment policy with end-user roles the CI account has a delegating assignment
# of (tools/new_role_group.ps1 -DelegatingRoles). The update phase swaps its role, which
# adds one assignment and removes the other. It is never made the default policy, and
# nothing is assigned to a mailbox.
resource "msexchangeserver_role_assignment_policy" "test" {
  name        = "TF-CI-Policy"
  description = local.updated ? "[TF-CI-TEST] updated" : "[TF-CI-TEST] created"
  roles       = local.updated ? ["MyContactInformation"] : ["MyBaseOptions"]
}

# ---------------------------------------------------------------------------
# Connectors: disabled, with documentation addresses and domains, so that
# they never send or accept mail.
# ---------------------------------------------------------------------------

resource "msexchangeserver_send_connector" "test" {
  name                     = "TF-CI-Send"
  address_spaces           = local.updated ? ["tf-ci-test.example", "tf-ci-partner.example;10"] : ["tf-ci-test.example"]
  smart_hosts              = ["smtp.tf-ci-test.example"]
  dns_routing_enabled      = false
  source_transport_servers = [local.server_name]
  max_message_size_mb      = 10
  require_tls              = local.updated
  tls_auth_level           = local.updated ? "EncryptionOnly" : null
  enabled                  = false
}

resource "msexchangeserver_receive_connector" "test" {
  name              = "${local.server_name}\\TF-CI-Receive"
  transport_role    = "FrontendTransport"
  bindings          = ["0.0.0.0:2526"]
  remote_ip_ranges  = local.updated ? ["192.0.2.10", "198.51.100.0/24"] : ["192.0.2.10"]
  permission_groups = ["ExchangeServers"]
  auth_mechanism    = ["Tls", "ExternalAuthoritative"]
  banner            = local.updated ? "220 TF-CI updated" : null
  enabled           = false
}

# ---------------------------------------------------------------------------
# Certificates: a self-signed certificate made by run.ps1, imported from its
# PFX and enabled for POP and SMTP. SMTP makes Exchange ask whether to replace
# the default SMTP certificate of the server: the provider answers No, which
# the data source checks. The update phase adds IMAP and IIS (HTTPS of the
# server) and makes it the default SMTP certificate. Before the destroy,
# run.ps1 applies with restore=true to give the services back to the original
# certificates: Exchange cannot take a service away from a certificate, and
# the provider does not remove a certificate still enabled for one.
# ---------------------------------------------------------------------------

resource "msexchangeserver_exchange_certificate" "test" {
  server          = var.exchange_server
  thumbprint      = var.test_certificate
  pfx_base64_wo   = var.test_pfx_base64
  pfx_password_wo = var.test_pfx_password
  friendly_name   = "TF-CI-Certificate"
}

resource "msexchangeserver_exchange_certificate_services" "test" {
  server     = msexchangeserver_exchange_certificate.test.server
  thumbprint = msexchangeserver_exchange_certificate.test.thumbprint
  services   = local.updated ? ["POP", "SMTP", "IMAP", "IIS"] : ["POP", "SMTP"]

  default_smtp_certificate = local.updated ? true : null
}

resource "msexchangeserver_exchange_certificate_services" "original" {
  count      = var.restore ? 1 : 0
  server     = var.exchange_server
  thumbprint = var.original_certificate
  services   = ["POP", "IMAP"]
}

resource "msexchangeserver_exchange_certificate_services" "original_iis" {
  count      = var.restore ? 1 : 0
  server     = var.exchange_server
  thumbprint = var.original_iis_certificate
  services   = ["IIS"]
}

resource "msexchangeserver_exchange_certificate_services" "original_smtp" {
  count      = var.restore ? 1 : 0
  server     = var.exchange_server
  thumbprint = var.original_smtp_certificate
  services   = ["SMTP"]

  default_smtp_certificate = true
}
