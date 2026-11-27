# role_group.ps1 - CRUD for role groups, with the same parameters as object.ps1.
# Role group specifics:
#   - members and the managers of the membership (ManagedBy) are never read nor
#     written: they come from the identity management process
#   - the provider's account is not a manager of the role groups it creates:
#     Set-RoleGroup and Remove-RoleGroup need -BypassSecurityGroupManagerCheck,
#     which the Role Management role allows
#   - a built-in role group (Organization Management, ...) is read, never
#     changed or removed: Update and Delete refuse it before any change
#   - after a creation, a read can reach a domain controller that does not
#     have the group yet: the script waits until the group is readable

param(
    [string]$Server                = "",
    [string]$Username              = "",
    [string]$Password              = "",

    [Parameter(Mandatory)] [ValidateSet("Get","Create","Update","Delete")] [string]$Action,

    [Parameter(Mandatory)] [ValidateSet("RoleGroup")] [string]$Noun,
    [Parameter(Mandatory)] [string]$Identity,
    [string]$Values     = "",
    [string]$Properties = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

. "$PSScriptRoot/auth.ps1" -Server $Server -Username $Username -Password $Password
. "$PSScriptRoot/common.ps1"

$splat = ConvertFrom-BridgeValues $Values
$props = @(ConvertFrom-BridgeJson $Properties)

# Get-BridgeRoleGroup returns the role group, or $null when it does not exist.
function Get-BridgeRoleGroup {
    try {
        Invoke-BridgeRetry { @(Get-RoleGroup -Identity $Identity) | Select-Object -First 1 }
    } catch {
        if (Test-BridgeNotFound $_.Exception.Message) { return $null }
        throw
    }
}

function Read-BridgeRoleGroup {
    $object = Get-BridgeRoleGroup
    if ($null -eq $object) { throw "$Noun '$Identity' couldn't be found." }
    $out = [ordered]@{ Name = [string](Get-BridgeProp $object "Name" "") }
    foreach ($p in $props) { $out[$p] = ConvertTo-BridgeValue (Get-BridgeProp $object $p) }
    ConvertTo-Json -Compress -Depth 4 -InputObject $out
}

# Assert-BridgeCustomRoleGroup refuses a built-in role group.
function Assert-BridgeCustomRoleGroup {
    $object = Get-BridgeRoleGroup
    if ($null -ne $object -and (Test-BridgeBuiltIn "RoleGroup" $object)) {
        [Console]::Error.WriteLine("$Noun $Action failed: '$Identity' is a built-in role group: it can be read, not changed.")
        exit 1
    }
    $object
}

try {
    switch ($Action) {
        "Get" {
            try {
                Read-BridgeRoleGroup
            } catch {
                if (Test-BridgeNotFound $_.Exception.Message) { exit 0 }
                throw
            }
        }

        "Create" {
            $new = @{}
            foreach ($k in $splat.Keys) { if ($null -ne $splat[$k]) { $new[$k] = $splat[$k] } }
            Invoke-BridgeRetry -Create { New-RoleGroup -Name $Identity @new | Out-Null }
            $created = Wait-BridgeConsistent -MaxAttempts 8 -Read { Get-BridgeRoleGroup } -Check { param($o) $null -ne $o }
            if ($null -eq $created) { throw "$Noun '$Identity' was created but is not readable yet." }
            Read-BridgeRoleGroup
        }

        "Update" {
            Assert-BridgeCustomRoleGroup | Out-Null
            if ($splat.Count -gt 0) {
                Invoke-BridgeRetry { Set-RoleGroup -Identity $Identity -BypassSecurityGroupManagerCheck @splat | Out-Null }
            }
            Read-BridgeRoleGroup
        }

        "Delete" {
            $object = Assert-BridgeCustomRoleGroup
            if ($null -ne $object) {
                try {
                    Remove-RoleGroup -Identity $Identity -BypassSecurityGroupManagerCheck @BridgeNoConfirm
                } catch {
                    if (-not (Test-BridgeNotFound $_.Exception.Message)) { throw }
                }
            }
            "{}"
        }
    }
} catch {
    [Console]::Error.WriteLine("$Noun $Action failed: $($_.Exception.Message)")
    exit 1
}
