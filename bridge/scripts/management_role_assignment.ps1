# management_role_assignment.ps1 - management role assignments of custom role
# groups (the role group goes to -SecurityGroup).
#
#   -Identity  assignment name ("" on Create: Exchange names it unless Name is set)
#   -Values    base64 JSON: Name, Role, RoleGroup, the scopes
#              (CustomRecipientWriteScope, ExclusiveRecipientWriteScope,
#              RecipientOrganizationalUnitScope, CustomConfigWriteScope,
#              ExclusiveConfigWriteScope: "" = none), RecipientRelativeWriteScope, Enabled
#
# Exchange reads a scope back in two parts: the kind in RecipientWriteScope /
# ConfigWriteScope, the scope itself (or the organizational unit) in
# CustomRecipientWriteScope / CustomConfigWriteScope. Read-BridgeAssignment
# gives each kind its own field, the way the configuration has them.
#   - any assignment can be read (data source, import); Create, Update and
#     Delete only touch a regular assignment of a custom role group: an
#     assignment of a built-in role group (Organization Management, ...), a
#     delegating assignment and an assignment of a policy or a user are refused
#     before any change
#   - the scopes are authoritative: on Update, a scope set in Exchange and left
#     out of the configuration is removed, which gives the role back its
#     built-in scope (Organization by default for the recipients)
#   - after a creation, a read can reach a domain controller that does not have
#     the object yet: the script waits for the role group, the role, the scopes
#     and the new assignment

param(
    [string]$Server                = "",
    [string]$Username              = "",
    [string]$Password              = "",

    [Parameter(Mandatory)] [ValidateSet("Get","Create","Update","Delete")] [string]$Action,

    [string]$Identity = "",
    [string]$Values   = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

. "$PSScriptRoot/auth.ps1" -Server $Server -Username $Username -Password $Password
. "$PSScriptRoot/common.ps1"

$wanted = ConvertFrom-BridgeJson $Values
$RecipientScopes = "CustomRecipientWriteScope", "ExclusiveRecipientWriteScope", "RecipientOrganizationalUnitScope"
$ConfigScopes = "CustomConfigWriteScope", "ExclusiveConfigWriteScope"

# Get-BridgeWanted returns a value of the configuration, or $Default.
function Get-BridgeWanted([string]$Name, $Default = "") {
    if ($null -ne $wanted -and $null -ne $wanted.PSObject.Properties[$Name]) { $wanted.$Name } else { $Default }
}

# Get-BridgeAssignment returns the assignment, or $null when it does not exist.
function Get-BridgeAssignment([string]$Name) {
    try {
        Invoke-BridgeRetry { @(Get-ManagementRoleAssignment -Identity $Name) | Select-Object -First 1 }
    } catch {
        if (Test-BridgeNotFound $_.Exception.Message) { return $null }
        throw
    }
}

# Wait-BridgeVisible waits until a read finds an object; it never fails: when the
# object is still missing, the cmdlet that needs it reports it.
function Wait-BridgeVisible([scriptblock]$Getter) {
    Wait-BridgeConsistent -MaxAttempts 6 -Check { param($o) $null -ne $o } -Read {
        try { Invoke-BridgeRetry $Getter } catch {
            if (-not (Test-BridgeNotFound $_.Exception.Message)) { throw }
            $null
        }
    } | Out-Null
}

# Get-BridgeAssignmentScopes returns the scopes of an assignment, one field per
# kind, and the built-in recipient scope Exchange reports.
function Get-BridgeAssignmentScopes($A) {
    $recipient = [string](Get-BridgeProp $A "RecipientWriteScope" "")
    $config = [string](Get-BridgeProp $A "ConfigWriteScope" "")
    $recipientValue = [string](Get-BridgeProp $A "CustomRecipientWriteScope" "")
    $configValue = [string](Get-BridgeProp $A "CustomConfigWriteScope" "")
    $s = [ordered]@{
        CustomRecipientWriteScope = ""; ExclusiveRecipientWriteScope = ""; RecipientOrganizationalUnitScope = ""
        CustomConfigWriteScope = ""; ExclusiveConfigWriteScope = ""; RecipientRelativeWriteScope = $recipient
    }
    # A named scope is not a relative one: RecipientRelativeWriteScope stays "".
    switch ($recipient) {
        "CustomRecipientScope"    { $s.CustomRecipientWriteScope = $recipientValue; $s.RecipientRelativeWriteScope = "" }
        "ExclusiveRecipientScope" { $s.ExclusiveRecipientWriteScope = $recipientValue; $s.RecipientRelativeWriteScope = "" }
        "OU"                      { $s.RecipientOrganizationalUnitScope = $recipientValue; $s.RecipientRelativeWriteScope = "" }
    }
    switch ($config) {
        "CustomConfigScope"    { $s.CustomConfigWriteScope = $configValue }
        "ExclusiveConfigScope" { $s.ExclusiveConfigWriteScope = $configValue }
    }
    $s
}

function Read-BridgeAssignment($A) {
    $out = [ordered]@{ Name = [string]$A.Name; Role = [string](Get-BridgeProp $A "Role" ""); RoleGroup = "" }
    if ([string](Get-BridgeProp $A "RoleAssigneeType" "") -eq "RoleGroup") {
        $out.RoleGroup = [string](Get-BridgeProp $A "RoleAssigneeName" "")
    }
    $scopes = Get-BridgeAssignmentScopes $A
    foreach ($k in $scopes.Keys) { $out[$k] = $scopes[$k] }
    $out.Enabled = [bool](Get-BridgeProp $A "Enabled" $true)
    ConvertTo-Json -Compress -InputObject $out
}

# Assert-BridgeRegularAssignment refuses an assignment the provider must not
# change.
function Assert-BridgeRegularAssignment($A) {
    if (-not (Test-BridgeBuiltIn "ManagementRoleAssignment" $A)) { return }
    $group = [string](Get-BridgeProp $A "RoleAssigneeName" "")
    $regular = [string](Get-BridgeProp $A "RoleAssigneeType" "") -eq "RoleGroup" -and
        [string](Get-BridgeProp $A "RoleAssignmentDelegationType" "") -eq "Regular"
    $message = if ($regular -and $BridgeBuiltInRoleGroups -contains $group) {
        "$($A.Name) belongs to the built-in role group ${group}: it can be read, not changed."
    } else {
        "$($A.Name) is not a regular assignment to a custom role group (a delegating assignment, or an assignment " +
        "to a policy, a user or a role group that cannot be read): it can be read, not changed."
    }
    [Console]::Error.WriteLine("ManagementRoleAssignment $Action failed: $message")
    exit 1
}

# Assert-BridgeCustomRoleGroup returns the role group, and refuses what is not a
# custom role group.
function Assert-BridgeCustomRoleGroup([string]$Group) {
    $found = Wait-BridgeConsistent -Check { param($o) $null -ne $o } -Read {
        try { Invoke-BridgeRetry { @(Get-RoleGroup -Identity $Group) | Select-Object -First 1 } } catch {
            if (-not (Test-BridgeNotFound $_.Exception.Message)) { throw }
            $null
        }
    }
    if ($null -eq $found) {
        [Console]::Error.WriteLine("ManagementRoleAssignment $Action failed: '$Group' is not a role group: roles are assigned to role groups only.")
        exit 1
    }
    if (Test-BridgeBuiltIn "RoleGroup" $found) {
        [Console]::Error.WriteLine("ManagementRoleAssignment $Action failed: '$Group' is a built-in role group: roles are assigned to custom role groups only.")
        exit 1
    }
}

try {
    switch ($Action) {
        "Get" {
            $a = Get-BridgeAssignment $Identity
            if ($null -eq $a) { exit 0 }
            Read-BridgeAssignment $a
        }

        "Create" {
            Assert-BridgeCustomRoleGroup $wanted.RoleGroup
            Wait-BridgeVisible { Get-ManagementRole -Identity $wanted.Role }
            foreach ($p in $RecipientScopes + $ConfigScopes) {
                $scope = [string](Get-BridgeWanted $p)
                # An organizational unit is not a management scope.
                if ($scope -and $p -ne "RecipientOrganizationalUnitScope") { Wait-BridgeVisible { Get-ManagementScope -Identity $scope } }
            }
            $new = @{ Role = $wanted.Role; SecurityGroup = $wanted.RoleGroup }
            if (Get-BridgeWanted "Name") { $new.Name = $wanted.Name }
            foreach ($p in $RecipientScopes + $ConfigScopes) { if (Get-BridgeWanted $p) { $new[$p] = $wanted.$p } }
            if (Get-BridgeWanted "RecipientRelativeWriteScope") { $new.RecipientRelativeWriteScope = $wanted.RecipientRelativeWriteScope }
            $created = Invoke-BridgeRetry -Create { New-ManagementRoleAssignment @new }
            $name = [string](@($created)[0].Name)
            $a = Wait-BridgeConsistent -MaxAttempts 8 -Read { Get-BridgeAssignment $name } -Check { param($o) $null -ne $o }
            if ($null -eq $a) { throw "ManagementRoleAssignment '$name' was created but is not readable yet." }
            if ((Get-BridgeWanted "Enabled" $true) -eq $false) {
                try {
                    Invoke-BridgeRetry { Set-ManagementRoleAssignment -Identity $name -Enabled $false }
                } catch {
                    # Left enabled and outside the state, the assignment would
                    # make the next apply fail on its name: remove it.
                    $failure = $_.Exception.Message
                    try { Remove-ManagementRoleAssignment -Identity $name @BridgeNoConfirm } catch {
                        $failure += " The new assignment '$name' could not be removed either: $($_.Exception.Message)"
                    }
                    throw $failure
                }
            }
            Read-BridgeAssignment (Get-BridgeAssignment $name)
        }

        "Update" {
            $current = Get-BridgeAssignment $Identity
            if ($null -eq $current) { throw "ManagementRoleAssignment '$Identity' couldn't be found." }
            Assert-BridgeRegularAssignment $current
            $have = Get-BridgeAssignmentScopes $current
            # One Set- per family (recipient scopes, configuration scopes,
            # Enabled): Exchange's parameter sets do not accept every scope
            # parameter together, so a change of both families is never one call.
            $setRecipient = @{}
            $setConfig = @{}
            $setEnabled = @{}

            # Recipient scope: one kind at a time; Exchange replaces the previous kind.
            $scoped = $false
            foreach ($p in $RecipientScopes) {
                $want = [string](Get-BridgeWanted $p)
                if ($want) { $scoped = $true }
                if ($want -and $want -ne $have[$p]) { $setRecipient[$p] = $want }
            }
            if (-not $scoped) {
                $relative = [string](Get-BridgeWanted "RecipientRelativeWriteScope")
                $hadScope = @($RecipientScopes | Where-Object { $have[$_] }).Count -gt 0
                if ($hadScope -or ($relative -and $relative -ne $have.RecipientRelativeWriteScope)) {
                    $setRecipient.RecipientRelativeWriteScope = if ($relative) { $relative } else { "Organization" }
                }
            }

            # Configuration scope: removing it sends $null.
            $scoped = $false
            foreach ($p in $ConfigScopes) {
                $want = [string](Get-BridgeWanted $p)
                if ($want) { $scoped = $true }
                if ($want -and $want -ne $have[$p]) { $setConfig[$p] = $want }
            }
            if (-not $scoped) {
                foreach ($p in $ConfigScopes) { if ($have[$p]) { $setConfig[$p] = $null } }
            }

            $enabled = Get-BridgeWanted "Enabled" $null
            if ($null -ne $enabled -and [bool]$enabled -ne [bool](Get-BridgeProp $current "Enabled" $true)) { $setEnabled.Enabled = [bool]$enabled }
            foreach ($set in @($setRecipient, $setConfig, $setEnabled)) {
                if ($set.Count -gt 0) { Invoke-BridgeRetry { Set-ManagementRoleAssignment -Identity $Identity @set } }
            }
            Read-BridgeAssignment (Get-BridgeAssignment $Identity)
        }

        "Delete" {
            $current = Get-BridgeAssignment $Identity
            if ($null -ne $current) {
                Assert-BridgeRegularAssignment $current
                try {
                    Remove-ManagementRoleAssignment -Identity $Identity @BridgeNoConfirm
                } catch {
                    if (-not (Test-BridgeNotFound $_.Exception.Message)) { throw }
                }
            }
            "{}"
        }
    }
} catch {
    [Console]::Error.WriteLine("ManagementRoleAssignment $Action failed: $($_.Exception.Message)")
    exit 1
}
