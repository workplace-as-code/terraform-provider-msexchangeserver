<#
.SYNOPSIS
    Checks on a test organization the minimum rights the provider needs; the
    role model you apply is your choice.

.DESCRIPTION
    Creates the least-privilege Exchange Server role group for the
    workplace-as-code/msexchangeserver Terraform provider and adds the
    provider's write account to it.

    The role group gets the management roles listed in $ProviderRoles, chosen
    by hand: the narrowest roles that contain the cmdlets the bridge scripts
    run. When the narrowest built-in role grants much more than the provider
    needs, the group gets a custom child role instead, which keeps only the
    cmdlets listed in $CustomRoles. The script does not pick roles
    itself: it checks with Exchange that these roles still contain every
    cmdlet of the provider, and stops if one is missing.

    The read account gets the built-in View-Only Organization Management role
    group, and a read role group with the custom roles of $ReadCustomRoles:
    the Get- cmdlets that View-Only Organization Management lacks, such as
    Get-AuthenticationPolicy. The script checks that both together contain
    every Get- cmdlet of the provider, and -ReadMember adds the read account
    to both.

    Without -Apply, the script only checks the roles and shows what it would do.

    Run it in the Exchange Management Shell as a member of Organization
    Management.

.PARAMETER Member
    Write account of the provider, as CONTOSO\svc-tf-exch-write.

.PARAMETER ReadMember
    Read account of the provider, as CONTOSO\svc-tf-exch-read. With -Apply,
    it is added to View-Only Organization Management and to the read role
    group.

.PARAMETER RoleGroupName
    Name of the role group to create.

.PARAMETER ReadRoleGroupName
    Name of the read role group. Without it, "<RoleGroupName>-read".

.PARAMETER CustomRolePrefix
    Prefix of the custom role names, followed by the name of each role in
    $CustomRoles or $ReadCustomRoles (for example CR-EXCH-TF- gives
    CR-EXCH-TF-Certificates).
    Without it, the custom roles are named "<RoleGroupName> <name>".

.PARAMETER CustomRoleNames
    Name of each custom role, by its name in $CustomRoles or $ReadCustomRoles, for naming
    conventions: @{ Certificates = "CR-EXCH-TF-CERT"; Databases = "CR-EXCH-TF-DB" }.
    It takes precedence over -CustomRolePrefix; the roles it does not list use
    the prefix.

.PARAMETER Apply
    Create the role group, or add the missing roles to it, and add the
    accounts. Without it, the script only shows what it would do.

.PARAMETER IncludeRoleManagement
    Also grant the Role Management role, needed by the Exchange RBAC resources
    (management scopes, roles, role groups, role assignments and role
    assignment policies). It lets the account add members to any role group:
    use it only for the pipeline that manages the Exchange delegation.

.PARAMETER DelegatingRoles
    With -IncludeRoleManagement, the roles the write group may hand out: each
    one gets a delegating assignment. Exchange requires it to create a custom
    role from a role (or one of its parents) and to assign a role to a role
    group or a role assignment policy, for example "Mail Recipients" or
    "MyBaseOptions". The operator running the script needs a delegating
    assignment of each of these roles.

.PARAMETER RemoveExtraRoles
    With -Apply, also remove from the existing role groups the roles that are
    not in $ProviderRoles, $CustomRoles or $ReadCustomRoles. The delegating
    assignments of -DelegatingRoles are kept. Without it, the script only lists
    them. A custom role that this script created and that nothing else is
    assigned is then deleted: after a rename, the old roles go away.

.EXAMPLE
    .\new_role_group.ps1

    Checks the roles and shows what the script would change.

.EXAMPLE
    .\new_role_group.ps1 -Member CONTOSO\svc-tf-exch-write -ReadMember CONTOSO\svc-tf-exch-read -Apply

.EXAMPLE
    .\new_role_group.ps1 -Member CONTOSO\svc-tf-exch-write -IncludeRoleManagement -DelegatingRoles "Mail Recipients","MyBaseOptions" -Apply

    Also grants Role Management and the right to hand out two roles, for the
    Exchange RBAC resources.

.EXAMPLE
    .\new_role_group.ps1 -RoleGroupName RG-EXCH-TERRAFORM -CustomRolePrefix CR-EXCH-TF- -CustomRoleNames @{ Certificates = "CR-EXCH-TF-CERT" }

    Checks the roles with the naming convention of the organization.
#>
[CmdletBinding()]
param(
    [string]$Member = "",
    [string]$ReadMember = "",
    [string]$RoleGroupName = "terraform-msexchangeserver",
    [string]$ReadRoleGroupName = "",
    [string]$CustomRolePrefix = "",
    [hashtable]$CustomRoleNames = @{},
    [switch]$Apply,
    [switch]$IncludeRoleManagement,
    [string[]]$DelegatingRoles = @(),
    [switch]$RemoveExtraRoles
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

# The built-in management roles of the role group. Change this list only in a
# pull request, after checking what the new role allows: the docs list the
# same roles (a unit test compares them).
$ProviderRoles = @(
    "Address Lists",
    "E-Mail Address Policies",
    "Journaling",
    "Organization Configuration",
    "Organization Transport Settings",
    "Receive Connectors",
    "Recipient Policies",
    "Remote and Accepted Domains",
    "Send Connectors",
    "Transport Rules"
)

# The custom roles: each one is a child of the Parent built-in role that keeps
# only Cmdlets, and is named after the role group followed by Name. A unit test
# checks that each list holds every cmdlet the bridge runs on its nouns. What
# each built-in role grants beyond the provider's needs:
# - Retention Management: Set-Mailbox for litigation holds and AccountDisabled,
#   and New-Mailbox. Set-ADServerSettings comes with the custom role: the
#   provider runs it once per session when domain_controller is set.
# - View-Only Recipients: Export-MailboxDiagnosticLogs and Set-UnifiedAuditSetting.
# - Exchange Virtual Directories: creates and removes virtual directories,
#   the PowerShell one included, and changes Set-CASMailbox.
# - Exchange Servers: DAG membership, server component states (maintenance
#   mode), database copies and every server setting. It is also the parent of
#   Transport Services: Transport Hygiene, the other role with
#   Set-TransportService, changes every anti-spam setting.
# - Databases: mounts, dismounts, moves and removes databases and mailboxes.
# - Exchange Server Certificates: Export-ExchangeCertificate exports private keys.
# - Audit Logs: Set-Mailbox, mailbox audit bypass and the audit log searches.
# - POP3 And IMAP4 Protocols: Set-ExchangeFeature, which approves or blocks the
#   features flighted to every server.
# - Organization Client Access: Set-CASMailbox (each user's protocols),
#   Set-OrganizationConfig, authentication servers and partner applications.
$CustomRoles = @(
    @{ Name = "Retention"; Parent = "Retention Management"; Cmdlets = @(
        "Get-Mailbox",
        "Get-RetentionPolicy",
        "Get-RetentionPolicyTag",
        "New-RetentionPolicy",
        "New-RetentionPolicyTag",
        "Remove-RetentionPolicy",
        "Remove-RetentionPolicyTag",
        "Set-ADServerSettings",
        "Set-RetentionPolicy",
        "Set-RetentionPolicyTag"
    ) },
    @{ Name = "Remote Mailboxes"; Parent = "View-Only Recipients"; Cmdlets = @(
        "Get-RemoteMailbox"
    ) },
    @{ Name = "Virtual Directories"; Parent = "Exchange Virtual Directories"; Cmdlets = @(
        "Get-ActiveSyncVirtualDirectory",
        "Get-AutodiscoverVirtualDirectory",
        "Get-EcpVirtualDirectory",
        "Get-MapiVirtualDirectory",
        "Get-OabVirtualDirectory",
        "Get-OwaVirtualDirectory",
        "Get-WebServicesVirtualDirectory",
        "Set-ActiveSyncVirtualDirectory",
        "Set-AutodiscoverVirtualDirectory",
        "Set-EcpVirtualDirectory",
        "Set-MapiVirtualDirectory",
        "Set-OabVirtualDirectory",
        "Set-OwaVirtualDirectory",
        "Set-WebServicesVirtualDirectory"
    ) },
    # Set-MapiVirtualDirectory -IISAuthenticationMethods is in Exchange Servers,
    # not in Exchange Virtual Directories: RBAC adds up both roles' parameters.
    # Exchange Servers has no Get-MapiVirtualDirectory: Virtual Directories
    # keeps it. Outlook Anywhere comes from Exchange Servers too: in Exchange
    # Virtual Directories, Get-OutlookAnywhere has no -Identity nor -Server.
    @{ Name = "Client Access"; Parent = "Exchange Servers"; Cmdlets = @(
        "Get-ClientAccessService",
        "Get-OutlookAnywhere",
        "Set-ClientAccessService",
        "Set-MapiVirtualDirectory",
        "Set-OutlookAnywhere"
    ) },
    @{ Name = "Transport Services"; Parent = "Exchange Servers"; Cmdlets = @(
        "Get-ExchangeServer",
        "Get-FrontendTransportService",
        "Get-TransportService",
        "Set-FrontendTransportService",
        "Set-TransportService"
    ) },
    @{ Name = "Databases"; Parent = "Databases"; Cmdlets = @(
        "Get-MailboxDatabase",
        "Set-MailboxDatabase"
    ) },
    @{ Name = "POP and IMAP"; Parent = "POP3 And IMAP4 Protocols"; Cmdlets = @(
        "Get-ImapSettings",
        "Get-PopSettings",
        "Set-ImapSettings",
        "Set-PopSettings"
    ) },
    @{ Name = "ActiveSync"; Parent = "Organization Client Access"; Cmdlets = @(
        "Get-ActiveSyncDeviceAccessRule",
        "Get-ActiveSyncOrganizationSettings",
        "New-ActiveSyncDeviceAccessRule",
        "Remove-ActiveSyncDeviceAccessRule",
        "Set-ActiveSyncDeviceAccessRule",
        "Set-ActiveSyncOrganizationSettings"
    ) },
    @{ Name = "Audit Log"; Parent = "Audit Logs"; Cmdlets = @(
        "Get-AdminAuditLogConfig",
        "Set-AdminAuditLogConfig"
    ) },
    @{ Name = "Certificates"; Parent = "Exchange Server Certificates"; Cmdlets = @(
        "Enable-ExchangeCertificate",
        "Get-ExchangeCertificate",
        "Import-ExchangeCertificate",
        "Remove-ExchangeCertificate"
    ) }
)

# The read custom roles: the Get- cmdlets of the provider that View-Only
# Organization Management does not contain, each from the narrowest role that
# has it. They go to the read role group, never to the write one.
# - Organization Configuration: Get-AuthenticationPolicy (View-Only
#   Configuration does not have it).
$ReadCustomRoles = @(
    @{ Name = "Read"; Parent = "Organization Configuration"; Cmdlets = @(
        "Get-AuthenticationPolicy"
    ) }
)
# The name of each custom role in the organization: -CustomRoleNames, then
# -CustomRolePrefix, then "<RoleGroupName> <name>".
$AllCustomRoles = @($CustomRoles) + @($ReadCustomRoles)
$unknownNames = @($CustomRoleNames.Keys | Where-Object { @($AllCustomRoles | ForEach-Object { $_.Name }) -notcontains $_ })
if ($unknownNames.Count -gt 0) {
    throw "-CustomRoleNames: unknown custom roles $($unknownNames -join ', '). Valid names: $(($AllCustomRoles | ForEach-Object { $_.Name }) -join ', ')."
}
foreach ($custom in $AllCustomRoles) {
    $custom.Role = if ($CustomRoleNames.ContainsKey($custom.Name)) { [string]$CustomRoleNames[$custom.Name] }
                   elseif ($CustomRolePrefix) { "$CustomRolePrefix$($custom.Name)" }
                   else { "$RoleGroupName $($custom.Name)" }
}
$duplicates = @($AllCustomRoles | Group-Object { $_.Role } | Where-Object { $_.Count -gt 1 } | ForEach-Object { $_.Name })
if ($duplicates.Count -gt 0) { throw "Several custom roles would have the same name: $($duplicates -join ', ')." }

# The built-in role group of the read account, and its read role group.
$ReadRoleGroup = "View-Only Organization Management"
if (-not $ReadRoleGroupName) { $ReadRoleGroupName = "$RoleGroupName-read" }
# -RemoveExtraRoles strips from the read role group every role but its own:
# it must never be the write group or the built-in one (-eq ignores case).
if ($ReadRoleGroupName -eq $RoleGroupName -or $ReadRoleGroupName -eq $ReadRoleGroup) {
    throw "-ReadRoleGroupName must name a group of its own, not '$ReadRoleGroupName'."
}

# Every Exchange cmdlet run by the provider's bridge scripts (bridge/scripts).
# A unit test (tools/tools_test.go) fails when this list drifts from the scripts.
$ProviderCmdlets = @(
    "Disable-JournalRule",
    "Disable-TransportRule",
    "Enable-ExchangeCertificate",
    "Enable-JournalRule",
    "Enable-TransportRule",
    "Get-AcceptedDomain",
    "Get-ActiveSyncDeviceAccessRule",
    "Get-ActiveSyncOrganizationSettings",
    "Get-ActiveSyncVirtualDirectory",
    "Get-AddressBookPolicy",
    "Get-AddressList",
    "Get-AdminAuditLogConfig",
    "Get-AuthenticationPolicy",
    "Get-ClientAccessService",
    "Get-EcpVirtualDirectory",
    "Get-EmailAddressPolicy",
    "Get-ExchangeCertificate",
    "Get-ExchangeServer",
    "Get-FrontendTransportService",
    "Get-GlobalAddressList",
    "Get-ImapSettings",
    "Get-JournalRule",
    "Get-Mailbox",
    "Get-MailboxDatabase",
    "Get-MapiVirtualDirectory",
    "Get-MobileDeviceMailboxPolicy",
    "Get-OabVirtualDirectory",
    "Get-OfflineAddressBook",
    "Get-OrganizationConfig",
    "Get-OutlookAnywhere",
    "Get-OwaMailboxPolicy",
    "Get-OwaVirtualDirectory",
    "Get-PopSettings",
    "Get-ReceiveConnector",
    "Get-RemoteDomain",
    "Get-RemoteMailbox",
    "Get-RetentionPolicy",
    "Get-RetentionPolicyTag",
    "Get-SendConnector",
    "Get-TransportConfig",
    "Get-TransportRule",
    "Get-TransportService",
    "Get-WebServicesVirtualDirectory",
    "Import-ExchangeCertificate",
    "New-AcceptedDomain",
    "New-ActiveSyncDeviceAccessRule",
    "New-AddressBookPolicy",
    "New-AddressList",
    "New-AuthenticationPolicy",
    "New-EmailAddressPolicy",
    "New-GlobalAddressList",
    "New-JournalRule",
    "New-MobileDeviceMailboxPolicy",
    "New-OfflineAddressBook",
    "New-OwaMailboxPolicy",
    "New-ReceiveConnector",
    "New-RemoteDomain",
    "New-RetentionPolicy",
    "New-RetentionPolicyTag",
    "New-SendConnector",
    "New-TransportRule",
    "Remove-AcceptedDomain",
    "Remove-ActiveSyncDeviceAccessRule",
    "Remove-AddressBookPolicy",
    "Remove-AddressList",
    "Remove-AuthenticationPolicy",
    "Remove-EmailAddressPolicy",
    "Remove-ExchangeCertificate",
    "Remove-GlobalAddressList",
    "Remove-JournalRule",
    "Remove-MobileDeviceMailboxPolicy",
    "Remove-OfflineAddressBook",
    "Remove-OwaMailboxPolicy",
    "Remove-ReceiveConnector",
    "Remove-RemoteDomain",
    "Remove-RetentionPolicy",
    "Remove-RetentionPolicyTag",
    "Remove-SendConnector",
    "Remove-TransportRule",
    "Set-ADServerSettings",
    "Set-AcceptedDomain",
    "Set-ActiveSyncDeviceAccessRule",
    "Set-ActiveSyncOrganizationSettings",
    "Set-ActiveSyncVirtualDirectory",
    "Set-AddressBookPolicy",
    "Set-AddressList",
    "Set-AdminAuditLogConfig",
    "Set-AuthenticationPolicy",
    "Set-ClientAccessService",
    "Set-EcpVirtualDirectory",
    "Set-EmailAddressPolicy",
    "Set-FrontendTransportService",
    "Set-GlobalAddressList",
    "Set-ImapSettings",
    "Set-JournalRule",
    "Set-MailboxDatabase",
    "Set-MapiVirtualDirectory",
    "Set-MobileDeviceMailboxPolicy",
    "Set-OabVirtualDirectory",
    "Set-OfflineAddressBook",
    "Set-OrganizationConfig",
    "Set-OutlookAnywhere",
    "Set-OwaMailboxPolicy",
    "Set-OwaVirtualDirectory",
    "Set-PopSettings",
    "Set-ReceiveConnector",
    "Set-RemoteDomain",
    "Set-RetentionPolicy",
    "Set-RetentionPolicyTag",
    "Set-SendConnector",
    "Set-TransportConfig",
    "Set-TransportRule",
    "Set-TransportService",
    "Set-WebServicesVirtualDirectory",
    "Update-EmailAddressPolicy"
)

# The cmdlets of the Exchange RBAC resources. They are in the Role Management
# role, which lets the account add members to any role group: they are checked
# and granted only with -IncludeRoleManagement. Exchange Server has no
# Set-ManagementRole: a custom role cannot change its description.
# A unit test fails when this list drifts from the scripts.
$RoleManagementCmdlets = @(
    "Add-ManagementRoleEntry",
    "Get-ManagementRole",
    "Get-ManagementRoleAssignment",
    "Get-ManagementRoleEntry",
    "Get-ManagementScope",
    "Get-RoleAssignmentPolicy",
    "Get-RoleGroup",
    "New-ManagementRole",
    "New-ManagementRoleAssignment",
    "New-ManagementScope",
    "New-RoleAssignmentPolicy",
    "New-RoleGroup",
    "Remove-ManagementRole",
    "Remove-ManagementRoleAssignment",
    "Remove-ManagementRoleEntry",
    "Remove-ManagementScope",
    "Remove-RoleAssignmentPolicy",
    "Remove-RoleGroup",
    "Set-ManagementRoleAssignment",
    "Set-ManagementRoleEntry",
    "Set-ManagementScope",
    "Set-RoleAssignmentPolicy",
    "Set-RoleGroup"
)
if ($DelegatingRoles.Count -gt 0 -and -not $IncludeRoleManagement) {
    throw "-DelegatingRoles needs -IncludeRoleManagement: only the Exchange RBAC resources hand out roles."
}
if ($IncludeRoleManagement) {
    $ProviderRoles = @($ProviderRoles) + "Role Management"
    $ProviderCmdlets = @($ProviderCmdlets) + $RoleManagementCmdlets
}

# Find-UncoveredCmdlets returns the cmdlets that none of $Roles contains.
# $RolesByCmdlet maps each cmdlet to the names of the roles containing it.
function Find-UncoveredCmdlets {
    param([hashtable]$RolesByCmdlet, [string[]]$Roles)
    @($RolesByCmdlet.Keys | Where-Object {
        $cmdlet = $_
        -not @($RolesByCmdlet[$cmdlet] | Where-Object { $Roles -contains $_ })
    } | Sort-Object)
}

# Allows the test suite to load the functions without running anything.
if ($env:MSEXCHANGESERVER_ROLEGROUP_NO_RUN) { return }

if (-not (Get-Command Get-ManagementRole -ErrorAction SilentlyContinue)) {
    throw "Run this script in the Exchange Management Shell."
}

Write-Host "Checking that the roles contain the $($ProviderCmdlets.Count) cmdlets of the provider..."
$unknownRoles = @(@($ProviderRoles) + @($DelegatingRoles) + @($AllCustomRoles | ForEach-Object { $_.Parent }) | Where-Object { -not (Get-ManagementRole -Identity $_ -ErrorAction SilentlyContinue) })
if ($unknownRoles.Count -gt 0) {
    throw "These roles do not exist in this organization: $($unknownRoles -join ', ')"
}

$rolesByCmdlet = @{}
foreach ($cmdlet in $ProviderCmdlets) {
    $rolesByCmdlet[$cmdlet] = @(Get-ManagementRoleEntry "*\$cmdlet" -ErrorAction SilentlyContinue |
        ForEach-Object { [string]$_.Role } | Sort-Object -Unique)
}

# Each custom role contains the cmdlets of its list that its parent contains,
# whether it exists yet or not.
foreach ($custom in $AllCustomRoles) {
    $parentCmdlets = @(Get-ManagementRoleEntry "$($custom.Parent)\*" | ForEach-Object { [string]$_.Name })
    $missingFromParent = @($custom.Cmdlets | Where-Object { $parentCmdlets -notcontains $_ })
    if ($missingFromParent.Count -gt 0) {
        throw "$($custom.Parent) no longer contains: $($missingFromParent -join ', '). Please open an issue on the provider, with this output."
    }
    foreach ($cmdlet in $custom.Cmdlets) {
        if ($rolesByCmdlet.ContainsKey($cmdlet)) { $rolesByCmdlet[$cmdlet] = @($rolesByCmdlet[$cmdlet]) + $custom.Role }
    }
}
$groupRoles = @($ProviderRoles) + @($CustomRoles | ForEach-Object { $_.Role })
$uncovered = @(Find-UncoveredCmdlets -RolesByCmdlet $rolesByCmdlet -Roles $groupRoles)
if ($uncovered.Count -gt 0) {
    $details = $uncovered | ForEach-Object { "  - $_ (in: $(@($rolesByCmdlet[$_]) -join ', '))" }
    throw ("The roles of the provider no longer contain these cmdlets:`n$($details -join "`n")`n" +
        "This Exchange version has moved them: please open an issue on the provider, with this output.")
}

# The read account runs the Get- cmdlets, and Set-ADServerSettings with domain_controller.
$readRoles = @(@(Get-ManagementRoleAssignment -RoleAssignee $ReadRoleGroup -Delegating:$false |
    ForEach-Object { [string]$_.Role }) + @($ReadCustomRoles | ForEach-Object { $_.Role }) | Sort-Object -Unique)
$readCmdlets = @{}
foreach ($cmdlet in $ProviderCmdlets | Where-Object { $_ -like "Get-*" -or $_ -eq "Set-ADServerSettings" }) {
    $readCmdlets[$cmdlet] = $rolesByCmdlet[$cmdlet]
}
$readUncovered = @(Find-UncoveredCmdlets -RolesByCmdlet $readCmdlets -Roles $readRoles)
if ($readUncovered.Count -gt 0) {
    Write-Warning "'$ReadRoleGroup' and '$ReadRoleGroupName' do not contain: $($readUncovered -join ', '). The read account cannot run them."
}

Write-Host ""
Write-Host "Management roles of '$RoleGroupName':"
$ProviderRoles | ForEach-Object { Write-Host "  - $_" }
$CustomRoles | ForEach-Object { Write-Host "  - $($_.Role) (custom role from $($_.Parent): $($_.Cmdlets -join ', '))" }
Write-Host "Management roles of '$ReadRoleGroupName', with '$ReadRoleGroup', for the read account:"
$ReadCustomRoles | ForEach-Object { Write-Host "  - $($_.Role) (custom role from $($_.Parent): $($_.Cmdlets -join ', '))" }

# Each custom role: entries to add or remove to match its list.
foreach ($custom in $AllCustomRoles) {
    $custom.Exists = [bool](Get-ManagementRole -Identity $custom.Role -ErrorAction SilentlyContinue)
    $entries = @()
    if ($custom.Exists) { $entries = @(Get-ManagementRoleEntry "$($custom.Role)\*" | ForEach-Object { [string]$_.Name }) }
    $custom.ToRemove = @($entries | Where-Object { $custom.Cmdlets -notcontains $_ })
    $custom.ToAdd = @($custom.Cmdlets | Where-Object { $entries -notcontains $_ })
    if (-not $custom.Exists) {
        Write-Host "The custom role '$($custom.Role)' will be created."
    } elseif ($custom.ToRemove.Count + $custom.ToAdd.Count -gt 0) {
        Write-Host "The custom role '$($custom.Role)' will be updated: add $($custom.ToAdd.Count) and remove $($custom.ToRemove.Count) cmdlets."
    }
}

# The description of the custom roles: it marks the roles this script created,
# which -RemoveExtraRoles may delete.
$CustomRoleDescription = "for the workplace-as-code/msexchangeserver Terraform provider"

# Get-ExtraRoles returns the roles of an existing role group that are not in
# $Roles nor in $Keep (the roles of -DelegatingRoles, which -RemoveExtraRoles
# never removes).
function Get-ExtraRoles([string]$Group, [string[]]$Roles, [string[]]$Keep = @()) {
    if (-not (Get-RoleGroup -Identity $Group -ErrorAction SilentlyContinue)) { return @() }
    $current = @((Get-RoleGroup -Identity $Group).Roles | ForEach-Object { (Get-ManagementRole -Identity $_).Name })
    @($current | Where-Object { $Roles -notcontains $_ -and $Keep -notcontains $_ } | Sort-Object)
}
$readGroupRoles = @($ReadCustomRoles | ForEach-Object { $_.Role })
foreach ($check in @(@{ Group = $RoleGroupName; Roles = $groupRoles; Keep = $DelegatingRoles }, @{ Group = $ReadRoleGroupName; Roles = $readGroupRoles; Keep = @() })) {
    $extra = @(Get-ExtraRoles $check.Group $check.Roles $check.Keep)
    if ($extra.Count -gt 0 -and -not ($Apply -and $RemoveExtraRoles)) {
        Write-Host ""
        Write-Warning ("'$($check.Group)' has roles the provider does not need: $($extra -join ', '). " +
            "Remove them with -Apply -RemoveExtraRoles.")
    }
}

if ($IncludeRoleManagement) {
    Write-Host ""
    $list = if ($DelegatingRoles.Count -gt 0) { $DelegatingRoles -join ", " } else { "none (use -DelegatingRoles)" }
    Write-Host "Roles '$RoleGroupName' may hand out (delegating assignments): $list"
} else {
    Write-Host ""
    Write-Host ("Role Management is not granted: the Exchange RBAC resources (management scopes, roles, role groups, " +
        "role assignments and role assignment policies) need -IncludeRoleManagement.")
}

if (-not $Apply) {
    Write-Host ""
    Write-Host "Nothing changed. Run again with -Member and -Apply to create or update '$RoleGroupName'."
    return
}
if (-not $Member) {
    throw "-Apply needs -Member."
}

# The custom roles first, so that the role groups never miss their cmdlets. A
# child role starts with every entry of its parent: the unneeded ones are removed.
foreach ($custom in $AllCustomRoles) {
    if (-not $custom.Exists) {
        New-ManagementRole -Name $custom.Role -Parent $custom.Parent -Description "Cmdlets of $($custom.Parent) $CustomRoleDescription" | Out-Null
        Write-Host "Created the custom role '$($custom.Role)'."
        $custom.ToRemove = @(Get-ManagementRoleEntry "$($custom.Role)\*" | ForEach-Object { [string]$_.Name } | Where-Object { $custom.Cmdlets -notcontains $_ })
        $custom.ToAdd = @()
    }
    foreach ($cmdlet in $custom.ToRemove) {
        Remove-ManagementRoleEntry -Identity "$($custom.Role)\$cmdlet" -Confirm:$false
    }
    foreach ($cmdlet in $custom.ToAdd) {
        Add-ManagementRoleEntry -Identity "$($custom.Role)\$cmdlet" | Out-Null
    }
    if ($custom.ToRemove.Count + $custom.ToAdd.Count -gt 0) {
        Write-Host "'$($custom.Role)' now contains: $($custom.Cmdlets -join ', ')."
    }
}

# Sync-RoleGroup creates the role group $Group with $Roles, or adds the
# missing roles to it; with -RemoveExtraRoles, it also removes the others.
function Sync-RoleGroup([string]$Group, [string[]]$Roles, [string]$Description, [string[]]$Keep = @()) {
    if (-not (Get-RoleGroup -Identity $Group -ErrorAction SilentlyContinue)) {
        New-RoleGroup -Name $Group -Roles $Roles -Description $Description | Out-Null
        Write-Host "Created role group '$Group'."
        return
    }
    $current = @((Get-RoleGroup -Identity $Group).Roles | ForEach-Object { (Get-ManagementRole -Identity $_).Name })
    foreach ($role in $Roles | Where-Object { $current -notcontains $_ }) {
        New-ManagementRoleAssignment -SecurityGroup $Group -Role $role | Out-Null
        Write-Host "Added role '$role' to '$Group'."
    }
    if (-not $RemoveExtraRoles) { return }
    foreach ($role in @(Get-ExtraRoles $Group $Roles $Keep)) {
        Get-ManagementRoleAssignment -RoleAssignee $Group -Role $role |
            Where-Object { $_.RoleAssigneeName -eq $Group } |
            Remove-ManagementRoleAssignment -Confirm:$false
        Write-Host "Removed role '$role' from '$Group'."
        # A custom role of this script that nothing else uses, such as the
        # old name of a renamed role.
        $old = Get-ManagementRole -Identity $role
        if (-not $old.IsRootRole -and "$($old.Description)" -like "*$CustomRoleDescription" -and
            @(Get-ManagementRoleAssignment -Role $role -Delegating:$false).Count -eq 0) {
            Remove-ManagementRole -Identity $role -Confirm:$false
            Write-Host "Deleted the custom role '$role'."
        }
    }
}
Sync-RoleGroup $RoleGroupName $groupRoles "Least-privilege roles for the workplace-as-code/msexchangeserver Terraform provider" $DelegatingRoles
if ($readGroupRoles.Count -gt 0) {
    Sync-RoleGroup $ReadRoleGroupName $readGroupRoles "Read roles for the workplace-as-code/msexchangeserver Terraform provider"
}

# Invoke-Replicated runs $Action again, for up to two minutes, while Exchange
# cannot find the object: a role group created a moment ago may not have
# reached the domain controller the next cmdlet reads.
function Invoke-Replicated([scriptblock]$Action) {
    $deadline = (Get-Date).AddMinutes(2)
    while ($true) {
        try { return & $Action } catch {
            if ($_.Exception.Message -notmatch "couldn't be found" -or (Get-Date) -gt $deadline) { throw }
            Start-Sleep -Seconds 5
        }
    }
}

# The roles the write group may hand out: one delegating assignment each. The
# operator must hold a delegating assignment of the role: Exchange refuses
# otherwise, and the message says which role.
function Add-DelegatingAssignment([string]$Role) {
    $existing = @(Get-ManagementRoleAssignment -RoleAssignee $RoleGroupName -Role $Role -Delegating $true -ErrorAction SilentlyContinue |
        Where-Object { [string]$_.RoleAssigneeName -eq $RoleGroupName })
    if ($existing.Count -gt 0) { return }
    try {
        Invoke-Replicated { New-ManagementRoleAssignment -SecurityGroup $RoleGroupName -Role $Role -Delegating -ErrorAction Stop | Out-Null }
    } catch {
        throw ("Cannot give '$RoleGroupName' a delegating assignment of '$Role'. The account running this script " +
            "needs a delegating assignment of that role itself. Exchange said: $($_.Exception.Message)")
    }
    Write-Host "'$RoleGroupName' can now hand out the role '$Role' (delegating assignment)."
}
foreach ($role in $DelegatingRoles) { Add-DelegatingAssignment $role }

# Add-RoleGroupMember fails when the account is already a member.
function Add-MissingMember([string]$Group, [string]$Account) {
    $user = Get-User -Identity $Account
    $members = @(Invoke-Replicated { Get-RoleGroupMember -Identity $Group -ErrorAction Stop } | ForEach-Object { [string]$_.Guid })
    if ($members -notcontains [string]$user.Guid) {
        Invoke-Replicated { Add-RoleGroupMember -Identity $Group -Member $user.Identity -BypassSecurityGroupManagerCheck -ErrorAction Stop }
        Write-Host "Added $Account to '$Group'."
    }
}
Add-MissingMember $RoleGroupName $Member
if ($ReadMember) {
    Add-MissingMember $ReadRoleGroup $ReadMember
    if ($readGroupRoles.Count -gt 0) { Add-MissingMember $ReadRoleGroupName $ReadMember }
}
Write-Host ("Done. Open a new session for the accounts to get their roles. Remove the write account from " +
    "Organization Management, or any other role group that grants more than the provider needs.")
