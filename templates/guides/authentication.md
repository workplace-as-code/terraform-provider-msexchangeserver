---
page_title: "Authentication Guide"
subcategory: "Guides"
---

# Authentication Guide

The provider opens a remote PowerShell session on an Exchange server, at `http://<server>/PowerShell/`, with **Kerberos** authentication: the default configuration of the Exchange PowerShell virtual directory. Kerberos encrypts the session even over HTTP.

## Requirements

- **A Windows machine joined to the Active Directory domain** of the Exchange organization (or to a trusted domain), to run Terraform. It uses Windows PowerShell 5.1, which is built into Windows: PowerShell 7 does not work with Exchange Server remote PowerShell, and no module needs to be installed, since the cmdlets come from the Exchange server.
- **The FQDN of an Exchange server** in `server`, as registered in Active Directory, for example `exch01.contoso.local`. Kerberos fails with an IP address or a short name; a DNS alias or load balancer name needs an alternate service account (see [Load balancer name](#load-balancer-name)).
- **Network access** from that machine to a domain controller (Kerberos, port 88) and to the Exchange server (HTTP, port 80).
- **An account** (its password in `username` / `password`, or the account Terraform runs as with [integrated authentication](#integrated-windows-authentication)) in a role group that holds the roles of [Permissions](#permissions), or in **Organization Management**, as `CONTOSO\svc-terraform` or `svc-terraform@contoso.local`. Exchange remote PowerShell only exposes the cmdlets that the account's management roles allow.

Check the connection from the Terraform machine before running Terraform:

```powershell
$cred    = Get-Credential "CONTOSO\svc-terraform"
$session = New-PSSession -ConfigurationName Microsoft.Exchange `
    -ConnectionUri "http://exch01.contoso.local/PowerShell/" `
    -Authentication Kerberos -Credential $cred
Invoke-Command -Session $session -ScriptBlock { Get-AcceptedDomain }
Remove-PSSession $session
```

## Permissions

The account needs a role group that holds the management roles with the cmdlets the provider runs: a least-privilege role group, with the roles of the tables below, or **Organization Management**. Unlike Organization Management, the least-privilege group cannot create, delete or change mailboxes and other recipients, nor create or remove servers, databases or virtual directories. Each resource page names the role it needs.

### Roles and cmdlets

`*-Noun` stands for every verb the provider runs on that noun (such as `Get-`, `New-`, `Set-`, `Remove-`, `Enable-` or `Update-`). A full name stands for that cmdlet only.

| Role | Cmdlets |
|---|---|
| **Address Lists** | `*-AddressBookPolicy`, `*-AddressList`, `*-GlobalAddressList`, `*-OfflineAddressBook` |
| **E-Mail Address Policies** | `*-EmailAddressPolicy` |
| **Journaling** | `*-JournalRule` |
| **Organization Configuration** | `*-AuthenticationPolicy`, `*-OrganizationConfig` |
| **Organization Transport Settings** | `*-TransportConfig` |
| **Receive Connectors** | `*-ReceiveConnector` |
| **Recipient Policies** | `*-MobileDeviceMailboxPolicy`, `*-OwaMailboxPolicy` |
| **Remote and Accepted Domains** | `*-AcceptedDomain`, `*-RemoteDomain` |
| **Send Connectors** | `*-SendConnector` |
| **Transport Rules** | `*-TransportRule` |

When a built-in role grants much more than the provider needs, a custom role created from it keeps only the provider's cmdlets:

| Custom role | From | Cmdlets | The built-in role can also |
|---|---|---|---|
| `terraform-msexchangeserver Retention` | **Retention Management** | `Get-RetentionPolicy`, `New-RetentionPolicy`, `Remove-RetentionPolicy`, `Set-RetentionPolicy`, `Get-RetentionPolicyTag`, `New-RetentionPolicyTag`, `Remove-RetentionPolicyTag`, `Set-RetentionPolicyTag`, `Get-Mailbox`, `Set-ADServerSettings` | Set litigation holds and disable accounts |
| `terraform-msexchangeserver Remote Mailboxes` | **View-Only Recipients** | `Get-RemoteMailbox` | Export mailbox diagnostic logs |
| `terraform-msexchangeserver Virtual Directories` | **Exchange Virtual Directories** | `Get-OwaVirtualDirectory`, `Set-OwaVirtualDirectory`, `Get-EcpVirtualDirectory`, `Set-EcpVirtualDirectory`, `Get-WebServicesVirtualDirectory`, `Set-WebServicesVirtualDirectory`, `Get-ActiveSyncVirtualDirectory`, `Set-ActiveSyncVirtualDirectory`, `Get-OabVirtualDirectory`, `Set-OabVirtualDirectory`, `Get-MapiVirtualDirectory`, `Set-MapiVirtualDirectory` | Create and remove virtual directories, the PowerShell one included |
| `terraform-msexchangeserver Client Access` | **Exchange Servers** | `Get-ClientAccessService`, `Set-ClientAccessService`, `Get-OutlookAnywhere`, `Set-OutlookAnywhere`, `Set-MapiVirtualDirectory` | Change DAG membership, server component states and every server setting |
| `terraform-msexchangeserver Transport Services` | **Exchange Servers** | `Get-ExchangeServer`, `Get-TransportService`, `Set-TransportService`, `Get-FrontendTransportService`, `Set-FrontendTransportService` | Change DAG membership, server component states and every server setting |
| `terraform-msexchangeserver Databases` | **Databases** | `Get-MailboxDatabase`, `Set-MailboxDatabase` | Mount, dismount, move and remove databases |
| `terraform-msexchangeserver Certificates` | **Exchange Server Certificates** | `Get-ExchangeCertificate`, `Import-ExchangeCertificate`, `Enable-ExchangeCertificate`, `Remove-ExchangeCertificate` | Export private keys |
| `terraform-msexchangeserver POP and IMAP` | **POP3 And IMAP4 Protocols** | `Get-PopSettings`, `Set-PopSettings`, `Get-ImapSettings`, `Set-ImapSettings` | Approve or block the features flighted to every server (`Set-ExchangeFeature`) |
| `terraform-msexchangeserver ActiveSync` | **Organization Client Access** | `Get-ActiveSyncOrganizationSettings`, `Set-ActiveSyncOrganizationSettings`, `Get-ActiveSyncDeviceAccessRule`, `New-ActiveSyncDeviceAccessRule`, `Remove-ActiveSyncDeviceAccessRule`, `Set-ActiveSyncDeviceAccessRule` | Change the protocols of each user (`Set-CASMailbox`), the organization configuration and the authentication servers |
| `terraform-msexchangeserver Audit Log` | **Audit Logs** | `Get-AdminAuditLogConfig`, `Set-AdminAuditLogConfig` | Change mailboxes, bypass mailbox auditing and search the audit logs |

The role names are suggestions: the provider does not depend on them. `Set-ADServerSettings` is only run with `domain_controller`. `Set-MapiVirtualDirectory` is in two roles, and Exchange adds up the parameters a cmdlet gets from each: `-IISAuthenticationMethods` (`iis_authentication_methods`) comes with **Exchange Servers**. The Outlook Anywhere cmdlets come from **Exchange Servers** too: in **Exchange Virtual Directories**, `Get-OutlookAnywhere` has no `-Identity` nor `-Server`.

On a Mailbox server with the anti-spam agents installed, the anti-spam resources (content, sender and recipient filtering, IP allow and block lists) need the built-in **Transport Hygiene** role.

#### Read-only account

A read-only account (for `terraform plan`) gets the built-in **View-Only Organization Management** role group, which includes the **View-Only Configuration** and **View-Only Recipients** roles, and a read role group for the `Get-` cmdlets that View-Only Organization Management lacks:

| Custom role | From | Cmdlets |
|---|---|---|
| `terraform-msexchangeserver Read` | **Organization Configuration** | `Get-AuthenticationPolicy` |

#### Exchange RBAC resources

`msexchangeserver_management_scope`, `msexchangeserver_management_role`, `msexchangeserver_role_group`, `msexchangeserver_management_role_assignment` and `msexchangeserver_role_assignment_policy` need the built-in **Role Management** role:

| Role | Cmdlets |
|---|---|
| **Role Management** | `*-ManagementRole`, `*-ManagementRoleAssignment`, `*-ManagementRoleEntry`, `*-ManagementScope`, `*-RoleAssignmentPolicy`, `*-RoleGroup` |

Exchange also requires a **delegating assignment** of each role the account hands out:

- To derive a custom role, the account needs a delegating assignment of the parent role or of one of its parents.
- To assign a role to a role group or to a role assignment policy, it needs a delegating assignment of that role or of its parent role.
- The data sources and `terraform query` of these resources only need the read roles above.

Limitations:

- Role Management lets the account change the members of any role group, Organization Management included.
- The account can only assign the roles it has a delegating assignment of; by default, only Organization Management has them.

### Create the role group

Run these commands in the Exchange Management Shell as a member of **Organization Management**.

First create each custom role you need from the tables above. A child role starts with every cmdlet of its parent: remove the others. Set the first three variables to the row of the role:

```powershell
$parent = "Audit Logs"
$role   = "terraform-msexchangeserver Audit Log"
$keep   = "Get-AdminAuditLogConfig", "Set-AdminAuditLogConfig"
New-ManagementRole -Name $role -Parent $parent
$remove = @(Get-ManagementRoleEntry "$role\*" | ForEach-Object { [string]$_.Name } |
    Where-Object { $keep -notcontains $_ })
foreach ($cmdlet in $remove) {
    Remove-ManagementRoleEntry -Identity "$role\$cmdlet" -Confirm:$false
}
```

Then create the role group with the roles you need, the custom roles included, and add the write account to it. With the Exchange RBAC resources, add `"Role Management"` to the list. With the anti-spam resources on a Mailbox server, add `"Transport Hygiene"` to the list:

```powershell
$prefix = "terraform-msexchangeserver"
$roles  = "Address Lists", "E-Mail Address Policies", "Journaling",
    "Organization Configuration", "Organization Transport Settings",
    "Receive Connectors", "Recipient Policies", "Remote and Accepted Domains",
    "Send Connectors", "Transport Rules",
    "$prefix Retention", "$prefix Remote Mailboxes", "$prefix Virtual Directories",
    "$prefix Client Access", "$prefix Transport Services", "$prefix Databases",
    "$prefix Certificates", "$prefix POP and IMAP", "$prefix ActiveSync", "$prefix Audit Log"
New-RoleGroup -Name $prefix -Roles $roles

Add-RoleGroupMember -Identity $prefix -BypassSecurityGroupManagerCheck `
    -Member (Get-User "CONTOSO\svc-terraform-write").Identity
```

For the read-only account, create the custom role of its table with the first block, then:

```powershell
$group = "terraform-msexchangeserver-read"
New-RoleGroup -Name $group -Roles "terraform-msexchangeserver Read"

$account = (Get-User "CONTOSO\svc-terraform-read").Identity
Add-RoleGroupMember -Identity "View-Only Organization Management" -Member $account `
    -BypassSecurityGroupManagerCheck
Add-RoleGroupMember -Identity $group -Member $account -BypassSecurityGroupManagerCheck
```

With the Exchange RBAC resources, add a delegating assignment of each role the account hands out, for example:

```powershell
New-ManagementRoleAssignment -SecurityGroup "terraform-msexchangeserver" `
    -Role "Mail Recipients" -Delegating
```

A role group created a moment ago may not be found until Active Directory has replicated it. The accounts get their roles in a new session, and keep the rights of every other role group they are members of. A new version of the provider can need more roles than an older one.

### Organization Management

Simpler, but broader: the account can run every Exchange cmdlet, including recipient, server and database management.

## Configuration

```hcl
provider "msexchangeserver" {
  server   = "exch01.contoso.local"
  username = var.username
  password = var.password
}
```

Or via environment variables, in PowerShell:

```powershell
$env:EXCHANGE_SERVER   = "exch01.contoso.local"
$env:EXCHANGE_USERNAME = "CONTOSO\svc-terraform"
$env:EXCHANGE_PASSWORD = "your-password"
```

A value set in the provider block takes precedence over the environment.

### Several Exchange servers

With `servers` instead of `server`, each connection goes to the first server in the list that accepts it, so Terraform still runs when a server is down. Servers whose `/PowerShell/healthcheck.htm` does not answer 200 (down, or in maintenance and about to restart) are tried last:

```hcl
provider "msexchangeserver" {
  servers     = ["exch01.contoso.local", "exch02.contoso.local"]
  auth_method = "integrated"
}
```

Or `$env:EXCHANGE_SERVERS = "exch01.contoso.local,exch02.contoso.local"`. Limitations:

- Each name is the FQDN of a server as registered in Active Directory.
- An authentication failure is not retried on the next server: each try would count as a failed logon of the account.
- Exchange chooses the server that runs the commands, whatever server the provider connects to: the list does not cover the failure of that server.

### Load balancer name

`server` can be the name of a load balancer in front of the Exchange servers, with these limitations:

- The name needs an alternate service account (ASA) deployed on every Exchange server, with the SPN `HTTP/<name>`: see [Configure Kerberos authentication for load-balanced Client Access services](https://learn.microsoft.com/exchange/architecture/client-access/kerberos-auth-for-load-balanced-client-access).
- With Kerberos, the connection stays on `http://`: Kerberos over HTTPS does not work with Exchange remote PowerShell. [Certificate authentication](#certificate-authentication) uses HTTPS.
- Exchange chooses the server that runs the commands, whatever server the load balancer picks: the load balancer does not cover the failure of that server.
- While the Exchange servers run different cumulative updates, the load balancer needs session affinity.

---

## Integrated Windows authentication

With `auth_method = "integrated"`, the provider connects with the **Windows identity of the process running Terraform**: no `username` and no `password` in the configuration, the CI variables or the job environment. The password of the account is typed once, in Windows, when the service or the scheduled task that runs Terraform is configured, or set there by the tool that rotates it (CyberArk, HashiCorp Vault).

```hcl
provider "msexchangeserver" {
  server      = "exch01.contoso.local"
  auth_method = "integrated"
}
```

Or `$env:EXCHANGE_AUTH_METHOD = "integrated"` with `EXCHANGE_SERVER`. Setting `username` or `password` (or `EXCHANGE_USERNAME` / `EXCHANGE_PASSWORD`) with `integrated` is an error: the provider never guesses which account you meant. Integrated authentication works with the `Mailbox` role only.

### Where Terraform runs

No interactive logon is needed: a **Windows service** or a **scheduled task** runs under its account, and its processes get that account's Kerberos tickets.

- **The account** is a classic Active Directory user (not a group managed service account: the Exchange management shell does not accept them), member of the Exchange role group the provider needs, as for the `password` method.
- **On the machine that runs Terraform**, joined to the domain, the account needs the **Log on as a service** right (or **Log on as a batch job** for a scheduled task). It never needs to be a local administrator.
- **A scheduled task** must use **Run whether user is logged on or not** with the password stored. With **Do not store password**, Windows runs the task without network credentials: the account gets no Kerberos ticket and the connection to Exchange fails.
- **A CI runner** is installed as a service, then set to run under that account. For GitLab Runner:

  1. Give the runner its own folder, for example `C:\GitLab-Runner-write`, where only **Administrators**, **SYSTEM** and the account have access: the account needs **Modify**, since the runner writes its `config.toml` (which holds the runner token) and the job builds there.
  2. Install the service without a password on the command line, where PowerShell history and process auditing would keep it:

     ```powershell
     .\gitlab-runner.exe install --working-directory C:\GitLab-Runner-write `
         --config C:\GitLab-Runner-write\config.toml --service gitlab-runner-write
     ```

  3. In **services.msc**, open the service, tab **Log On**: choose **This account**, enter `CONTOSO\svc-terraform-write` and its password, then restart the service. Windows grants the account **Log on as a service** at the same time.

### One read account and one write account

The Exchange rights are those of the account the runner runs as. To keep `terraform plan` read-only, use **two runners** on the machine, each a service under its own account:

| Runner | Account | Exchange role group | Runs |
|---|---|---|---|
| tag `exchange-read` | `CONTOSO\svc-terraform-read` | View-Only Organization Management and `terraform-msexchangeserver-read` | `plan` on merge requests, scheduled drift detection |
| tag `exchange-write` | `CONTOSO\svc-terraform-write` | `terraform-msexchangeserver` (see [Permissions](#permissions)) | `apply` only, from the default branch |

Register the write runner as a **protected** runner, so that it only runs jobs of protected branches: a merge request cannot run code under the write account. The pipeline picks the runner by tag:

```yaml
variables:
  EXCHANGE_SERVER: exch01.contoso.local
  EXCHANGE_AUTH_METHOD: integrated

plan:
  tags: [exchange-read]
  script:
    - terraform plan "-out=plan.cache"
  artifacts:
    paths: [plan.cache]

apply:
  tags: [exchange-write]
  needs: [plan]
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
      when: manual
  script:
    # The plan reviewed on the read runner, passed as an artifact
    - terraform apply plan.cache
```

If the read account or the pipeline of a merge request is misused, the configuration can be read but not changed.

### Checking the account

From a PowerShell session running as the account (for example `runas /user:CONTOSO\svc-terraform-read powershell.exe` on a test machine), the same check as above without `-Credential`:

```powershell
whoami
$session = New-PSSession -ConfigurationName Microsoft.Exchange `
    -ConnectionUri "http://exch01.contoso.local/PowerShell/" -Authentication Kerberos
Invoke-Command -Session $session -ScriptBlock { Get-AcceptedDomain }
Remove-PSSession $session
```

When the connection fails, the provider's error names the account it ran as: `Failed to connect to Exchange Server (exch01.contoso.local) as CONTOSO\svc-terraform-read: ...`. Check that the machine is joined to the domain, that `server` is the FQDN registered in Active Directory, that `klist` shows a ticket for the account, and that the account is a member of an Exchange role group.

---

## Certificate authentication

With `auth_method = "certificate"`, the provider connects over HTTPS (`https://<server>/PowerShell/`) with a client certificate, which Active Directory maps to the account. There is no password in the configuration, and the private key can be non-exportable.

```hcl
provider "msexchangeserver" {
  server                 = "exch01.contoso.local"
  auth_method            = "certificate"
  certificate_thumbprint = "0123456789ABCDEF0123456789ABCDEF01234567"
}
```

Or `$env:EXCHANGE_AUTH_METHOD = "certificate"` and `$env:EXCHANGE_CERTIFICATE_THUMBPRINT`. Requirements:

- **The certificate, with its private key, in the Personal store of the Windows account running Terraform** (`Cert:\CurrentUser\My`), issued for client authentication by a CA that the Exchange servers trust.
- **That CA in the NTAuth store** of the forest (`certutil -dspublish -f <ca.cer> NTAuthCA`), or issued by an enterprise CA, which is there already.
- **On each Exchange server**, the IIS feature Client Certificate Mapping Authentication (`Web-Client-Auth`), enabled on the PowerShell virtual directory:

  ```powershell
  $section = "system.webServer/security/authentication/clientCertificateMappingAuthentication"
  & $env:windir\system32\inetsrv\appcmd.exe set config "Default Web Site/PowerShell/" `
      -section:$section /enabled:True /commit:apphost
  ```

- **The mapping on the account** (`altSecurityIdentities`), with the issuer and subject written exactly as Windows shows them, separated by a comma and a space:

  ```powershell
  $cert = Get-Item Cert:\CurrentUser\My\<thumbprint>
  $mapping = "X509:<I>$($cert.Issuer)<S>$($cert.Subject)"
  Set-ADUser svc-terraform -Add @{ altSecurityIdentities = $mapping }
  ```

Limitations:

- `server` (or each name of `servers`, or the load balancer name) must match a name of the HTTPS certificate of the Exchange servers.
- The Exchange servers cache the mapping: after changing it, recycle `MSExchangePowerShellFrontEndAppPool` or wait. When no account is mapped, Exchange answers with an HTTP error page and logs event 103 of MSExchange Certificate Authentication Module.
- Not available with the `Edge` role.

---

## Edge Transport servers

An Edge Transport server sits in the perimeter network, outside the domain, and has no remote PowerShell endpoint: it is managed with the Exchange management snap-in, and its configuration is its own (with the accepted and remote domains copied by EdgeSync when it is subscribed). Manage it with a separate provider block whose `role` is `Edge`, usually with an alias next to the block of the organization:

```hcl
provider "msexchangeserver" {
  server   = "exch01.contoso.local"
  username = var.username
  password = var.password
}

provider "msexchangeserver" {
  alias    = "edge01"
  role     = "Edge"
  server   = "edge01.perimeter.contoso.com"
  username = "EDGE01\\Administrator"
  password = var.edge_password
}

resource "msexchangeserver_transport_rule" "edge_quarantine" {
  provider = msexchangeserver.edge01
  # ...
}
```

The provider connects to an Edge Transport server in one of two ways:

- **Remotely**, with `server` set: a WinRM session (PowerShell remoting, port 5985) with **Negotiate** authentication and a **local administrator** of the Edge server, which loads the Exchange snap-in there. WinRM must be enabled on the Edge server (`Enable-PSRemoting`), the perimeter firewall must allow the connection, and, since the Edge server is not in the domain, the Terraform machine must trust it: `Set-Item WSMan:\localhost\Client\TrustedHosts -Value edge01.perimeter.contoso.com -Concatenate`.
- **Locally**, without `server`: Terraform runs on the Edge server itself, as a local administrator, and loads the snap-in in its own PowerShell process. `username` and `password` are not used.

With the `Edge` role, only the resources that exist on an Edge Transport server can be planned: `msexchangeserver_transport_rule` (where the `Quarantine` action is only available on Edge), `msexchangeserver_accepted_domain`, `msexchangeserver_remote_domain` and `msexchangeserver_transport_config`. While the server is subscribed to EdgeSync, Exchange refuses changes to the accepted and remote domains on the Edge server: manage them on the organization instead.

---

## Storing Secrets Safely

Never commit the password to version control. Pass it through `EXCHANGE_PASSWORD` or a `sensitive` variable, filled from a secret store at run time: HashiCorp Vault, Azure Key Vault, or the secrets of your CI system (GitHub Actions, Azure DevOps, GitLab).

With [integrated Windows authentication](#integrated-windows-authentication), there is no password to pass at all: the account's password stays in the Windows service configuration.

Use a dedicated service account for Terraform rather than a personal administrator account, so that its rights and its activity in the Exchange admin audit log stay separate.

---

## Runtime tuning

These optional environment variables control how the provider runs PowerShell:

| Variable | Default | Purpose |
|---|---|---|
| `EXCHANGE_SCRIPT_TIMEOUT` | `10m` | Maximum duration of one bridge script run, as a Go duration. |
| `EXCHANGE_MAX_CONCURRENCY` | `4` | Maximum number of PowerShell processes running at once. Lower it to reduce the load on the Exchange server. |
| `EXCHANGE_BRIDGE_DIR` | unset | Run the bridge scripts from this folder instead of the copy embedded in the provider. For script development only. |
| `EXCHANGE_BRIDGE_MODE` | `persistent` | `persistent` keeps up to `EXCHANGE_MAX_CONCURRENCY` PowerShell processes alive and reuses their Exchange connection. `oneshot` starts a new process, and a new connection, for every operation. Use it only for troubleshooting. |
| `EXCHANGE_WORKER_MAX_REQUESTS` | `200` | Number of operations a persistent PowerShell process serves before it is replaced. |

In persistent mode, a process that hits an error, a timeout or a crash is discarded and the next operation starts a fresh one. The processes disconnect from Exchange when Terraform finishes.

---

## Troubleshooting

Kerberos, WinRM, access and role errors are covered in the [Troubleshooting guide](https://registry.terraform.io/providers/workplace-as-code/msexchangeserver/latest/docs/guides/troubleshooting).
