# Terraform Provider for Microsoft Exchange Server

Manage an on-premises Exchange Server organization as code with Terraform: mail flow rules and connectors, accepted and remote domains, client and mobile device policies, email address and retention policies, organization settings, and the settings of each server (virtual directories, Outlook Anywhere, certificates, mailbox databases), Edge Transport servers included.

[![CI](https://github.com/workplace-as-code/terraform-provider-msexchangeserver/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/workplace-as-code/terraform-provider-msexchangeserver/actions/workflows/ci.yml)
[![Terraform Registry](https://img.shields.io/github/v/release/workplace-as-code/terraform-provider-msexchangeserver?label=registry&logo=terraform&color=7B42BC)](https://registry.terraform.io/providers/workplace-as-code/msexchangeserver/latest)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

> [!WARNING]
> **Use at your own risk.** This is a community project, maintained on a best-effort basis and provided as is, without warranty (MIT license). Each release is tested by hand on a lab before it is published; nothing is tested continuously against an Exchange Server organization. Run `terraform plan` and try your configuration on a non-production organization before applying it to production.

- Review every change with `terraform plan` before it reaches Exchange
- Detect configuration drift made in the Exchange admin center or the Exchange Management Shell
- Adopt existing objects safely: attributes left out of the configuration are never written
- Start from an existing organization: `terraform query` finds its objects and generates their configuration
- Keep a full audit trail in version control

The provider is **experimental**: see [Resources and availability](docs/guides/availability.md).

---

## Quick Start

Terraform runs on a Windows machine joined to the Active Directory domain of the Exchange organization. The provider opens an Exchange remote PowerShell session with Kerberos.

```hcl
terraform {
  required_providers {
    msexchangeserver = {
      source  = "workplace-as-code/msexchangeserver"
      version = "~> 0.8"
    }
  }
}

provider "msexchangeserver" {
  server   = "exch01.contoso.local" # FQDN registered in Active Directory
  username = var.username           # CONTOSO\svc-terraform
  password = var.password
}

# Never auto-forward mail to a partner domain
resource "msexchangeserver_remote_domain" "partner" {
  name                 = "Partner"
  domain_name          = "partner.example"
  auto_forward_enabled = false
}
```

---

## Supported Resources

| Category | Resources |
|---|---|
| Mail flow | `msexchangeserver_transport_rule`, `msexchangeserver_accepted_domain`, `msexchangeserver_remote_domain`, `msexchangeserver_transport_config`, `msexchangeserver_send_connector`, `msexchangeserver_receive_connector`, `msexchangeserver_journal_rule` |
| Clients and devices | `msexchangeserver_owa_mailbox_policy`, `msexchangeserver_mobile_device_mailbox_policy`, `msexchangeserver_activesync_organization_settings`, `msexchangeserver_activesync_device_access_rule` |
| Address books | `msexchangeserver_address_list`, `msexchangeserver_global_address_list`, `msexchangeserver_offline_address_book`, `msexchangeserver_address_book_policy` |
| Role-based access control | `msexchangeserver_management_role`, `msexchangeserver_management_role_assignment`, `msexchangeserver_management_scope`, `msexchangeserver_role_assignment_policy`, `msexchangeserver_role_group` |
| Organization | `msexchangeserver_organization_config`, `msexchangeserver_email_address_policy`, `msexchangeserver_retention_policy`, `msexchangeserver_retention_policy_tag`, `msexchangeserver_admin_audit_log_config`, `msexchangeserver_authentication_policy` |
| Servers | `msexchangeserver_owa_virtual_directory`, `msexchangeserver_ecp_virtual_directory`, `msexchangeserver_web_services_virtual_directory`, `msexchangeserver_activesync_virtual_directory`, `msexchangeserver_oab_virtual_directory`, `msexchangeserver_mapi_virtual_directory`, `msexchangeserver_outlook_anywhere`, `msexchangeserver_client_access_service`, `msexchangeserver_mailbox_database`, `msexchangeserver_transport_service`, `msexchangeserver_frontend_transport_service`, `msexchangeserver_pop_settings`, `msexchangeserver_imap_settings`, `msexchangeserver_exchange_certificate`, `msexchangeserver_exchange_certificate_services` |
| Edge Transport | `msexchangeserver_content_filter_config`, `msexchangeserver_sender_filter_config`, `msexchangeserver_recipient_filter_config`, `msexchangeserver_ip_allow_list_config`, `msexchangeserver_ip_block_list_config`, `msexchangeserver_ip_block_list_providers_config`, `msexchangeserver_ip_allow_list_entry`, `msexchangeserver_ip_block_list_entry`, `msexchangeserver_ip_block_list_provider`, `msexchangeserver_address_rewrite_entry` |

Data sources: `msexchangeserver_accepted_domain`, `msexchangeserver_accepted_domains`, `msexchangeserver_mailbox`, `msexchangeserver_organization_config`, `msexchangeserver_remote_mailbox`, `msexchangeserver_exchange_certificate`, and one for every named resource (`msexchangeserver_transport_rule`, `msexchangeserver_remote_domain`, ...): it reads an existing object by name with the attributes of the resource.

### Related provider

- [workplace-as-code/msexchangeonline](https://github.com/workplace-as-code/terraform-provider-msexchangeonline): Exchange Online, built on the same PowerShell bridge.

---

## Installation

### Requirements
- Terraform >= 1.5, on a Windows machine joined to the Active Directory domain, with Windows PowerShell 5.1 (built into Windows)
- The FQDN of an Exchange server (or several in `servers`, tried in order), and an account in an Exchange role group. [`tools/new_role_group.ps1`](tools/new_role_group.ps1) creates one with only the roles the provider needs, instead of Organization Management (see the [Authentication guide](docs/guides/authentication.md))
- The account's password, the Kerberos identity Terraform runs as (`auth_method = "integrated"`), or a client certificate mapped to the account (`auth_method = "certificate"`, over HTTPS)

The PowerShell bridge scripts are embedded in the provider binary: nothing else needs to be installed. The provider keeps a few PowerShell processes open during a run, so the remote session is opened once per process instead of once per resource (see [Performance tuning](#performance-tuning)).

### Performance tuning

| Variable | Default | Effect |
|---|---|---|
| `EXCHANGE_MAX_CONCURRENCY` | `4` | Maximum number of PowerShell processes running at once |
| `EXCHANGE_SCRIPT_TIMEOUT` | `10m` | Maximum duration of one bridge call |
| `EXCHANGE_BRIDGE_MODE` | `persistent` | `oneshot` starts a new PowerShell process for every call |
| `EXCHANGE_WORKER_MAX_REQUESTS` | `200` | Requests served by a PowerShell process before it is replaced |
| `EXCHANGE_BRIDGE_DIR` | unset | Run the bridge scripts from this folder instead of the embedded copy (script development only) |

---

## Documentation

- [Getting Started](docs/guides/getting_started.md)
- [Authentication](docs/guides/authentication.md)
- [Import an existing organization](docs/guides/import_existing.md)
- [Detect drift in CI](docs/guides/drift_detection.md)
- [Resources and availability](docs/guides/availability.md)
- [Troubleshooting](docs/guides/troubleshooting.md)
- [All Resources](docs/resources/)
- [All Data Sources](docs/data-sources/)

---

## Contributing

Contributions are welcome. Read the [contributing guide](CONTRIBUTING.md), then open an issue for a [bug](.github/ISSUE_TEMPLATE/bug_report.md), a [feature](.github/ISSUE_TEMPLATE/feature_request.md) or a [new resource](.github/ISSUE_TEMPLATE/new_resource.md).

## License

[MIT](LICENSE)
