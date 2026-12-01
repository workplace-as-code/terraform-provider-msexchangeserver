# role_assignment_policy.ps1 - role assignment policies and their end-user
# roles. The policy owns its role assignments: Create gives it its roles, Update
# adds and removes them to match Roles.
#
#   -Identity  policy name
#   -Values    base64 JSON: Roles, Description
#
# Output: Name, Description, IsDefault, Roles (sorted, role names).
#   - the built-in policy can be read, never changed; a policy that is the
#     default (the built-in one, or one made the default outside Terraform)
#     is never removed, and the check comes before any assignment is removed
#   - Exchange refuses to remove a policy that still has role assignments:
#     Delete removes them first
#   - after a creation, a read can reach a domain controller that does not have
#     the policy yet: the script waits until the policy has its roles

param(
    [string]$Server                = "",
    [string]$Username              = "",
    [string]$Password              = "",

    [Parameter(Mandatory)] [ValidateSet("Get","Create","Update","Delete")] [string]$Action,

    [Parameter(Mandatory)] [string]$Identity,
    [string]$Values = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

. "$PSScriptRoot/auth.ps1" -Server $Server -Username $Username -Password $Password
. "$PSScriptRoot/common.ps1"

$wanted = ConvertFrom-BridgeJson $Values

# Get-BridgePolicy returns the policy, or $null when it does not exist.
function Get-BridgePolicy {
    try {
        Invoke-BridgeRetry { @(Get-RoleAssignmentPolicy -Identity $Identity) | Select-Object -First 1 }
    } catch {
        if (Test-BridgeNotFound $_.Exception.Message) { return $null }
        throw
    }
}

# Get-BridgePolicyRoles returns the names of the roles of the policy.
function Get-BridgePolicyRoles($Policy) {
    [string[]]@(@(Get-BridgeProp $Policy "AssignedRoles" @()) | ForEach-Object {
        # A role may come back as an identity ("\MyBaseOptions"): keep the name.
        @("$_" -split '\\' | Where-Object { $_ })[-1]
    } | Sort-Object)
}

function Read-BridgePolicy($Policy) {
    ConvertTo-Json -Compress -InputObject ([ordered]@{
        Name        = [string]$Policy.Name
        Description = [string](Get-BridgeProp $Policy "Description" "")
        IsDefault   = [bool](Get-BridgeProp $Policy "IsDefault" $false)
        Roles       = @(Get-BridgePolicyRoles $Policy)
    })
}

# Get-BridgePolicyAssignments returns the assignments that give the policy a
# role (the ones of a role group or a user that have the same name are not).
function Get-BridgePolicyAssignments([string]$Role = "") {
    $found = Invoke-BridgeRetry {
        if ($Role) { Get-ManagementRoleAssignment -RoleAssignee $Identity -Role $Role } else { Get-ManagementRoleAssignment -RoleAssignee $Identity }
    }
    @(@($found) | Where-Object { [string](Get-BridgeProp $_ "RoleAssigneeType" "") -eq "RoleAssignmentPolicy" })
}

# Assert-BridgeCustomPolicy refuses to change the built-in policy.
function Assert-BridgeCustomPolicy($Policy) {
    if (-not (Test-BridgeBuiltIn "RoleAssignmentPolicy" $Policy)) { return }
    [Console]::Error.WriteLine("RoleAssignmentPolicy $Action failed: $($Policy.Name) is a built-in role assignment policy: it can be read, not changed.")
    exit 1
}

try {
    switch ($Action) {
        "Get" {
            $p = Get-BridgePolicy
            if ($null -eq $p) { exit 0 }
            Read-BridgePolicy $p
        }

        "Create" {
            $new = @{ Name = $Identity; Roles = [string[]]@($wanted.Roles) }
            if ($null -ne $wanted.PSObject.Properties["Description"]) { $new.Description = $wanted.Description }
            Invoke-BridgeRetry -Create { New-RoleAssignmentPolicy @new | Out-Null }
            $count = @($wanted.Roles).Count
            $p = Wait-BridgeConsistent -MaxAttempts 8 -Read { Get-BridgePolicy } -Check {
                param($o) $null -ne $o -and @(Get-BridgePolicyRoles $o).Count -eq $count
            }
            if ($null -eq $p) { throw "RoleAssignmentPolicy '$Identity' was created but is not readable yet." }
            Read-BridgePolicy $p
        }

        "Update" {
            $p = Get-BridgePolicy
            if ($null -eq $p) { throw "RoleAssignmentPolicy '$Identity' couldn't be found." }
            Assert-BridgeCustomPolicy $p
            if ($null -ne $wanted.PSObject.Properties["Description"] -and [string](Get-BridgeProp $p "Description" "") -ne $wanted.Description) {
                Invoke-BridgeRetry { Set-RoleAssignmentPolicy -Identity $Identity -Description $wanted.Description }
            }

            $current = @(Get-BridgePolicyRoles $p)
            foreach ($role in @($wanted.Roles)) {
                if (@($current | Where-Object { $_ -ieq $role }).Count -eq 0) {
                    Invoke-BridgeRetry -Create { New-ManagementRoleAssignment -Policy $Identity -Role $role | Out-Null }
                }
            }
            foreach ($role in $current) {
                if (@(@($wanted.Roles) | Where-Object { $_ -ieq $role }).Count -eq 0) {
                    foreach ($a in (Get-BridgePolicyAssignments $role)) {
                        Invoke-BridgeRetry { Remove-ManagementRoleAssignment -Identity ([string]$a.Name) @BridgeNoConfirm }
                    }
                }
            }
            Read-BridgePolicy (Get-BridgePolicy)
        }

        "Delete" {
            $p = Get-BridgePolicy
            if ($null -ne $p) {
                # Before any assignment is removed: the default policy would be
                # left without its roles when the removal of the policy fails.
                if ([bool](Get-BridgeProp $p "IsDefault" $false)) {
                    [Console]::Error.WriteLine("RoleAssignmentPolicy Delete failed: $($p.Name) is the default role assignment policy: " +
                        "make another policy the default first, or stop managing it with a removed block (destroy = false).")
                    exit 1
                }
                Assert-BridgeCustomPolicy $p
                $removed = [System.Collections.Generic.List[string]]::new()
                $removingPolicy = $false
                try {
                    foreach ($a in (Get-BridgePolicyAssignments)) {
                        $role = @("$(Get-BridgeProp $a 'Role' '')" -split '\\' | Where-Object { $_ })[-1]
                        # [ref] variables: a plain $tries++ would write a copy in the child scope.
                        # "Not found" is decided inside the scriptblock: Invoke-BridgeRetry must not
                        # see it. After a retry, an earlier attempt did the removal.
                        $tries = [ref]0
                        $missing = [ref]$null
                        # When the removal gives up, Exchange may have done it: read again. The
                        # assignment is gone: it counts as removed. Still there, or the read fails:
                        # the error of the removal stands, never the one of the read.
                        try {
                            Invoke-BridgeRetry {
                                $tries.Value++
                                try { Remove-ManagementRoleAssignment -Identity ([string]$a.Name) @BridgeNoConfirm } catch {
                                    if (-not (Test-BridgeNotFound $_.Exception.Message)) { throw }
                                    if ($tries.Value -eq 1) { $missing.Value = $_ }
                                }
                            }
                        } catch {
                            $removalError = $_
                            $name = [string]$a.Name
                            if (-not $name) { throw $removalError }
                            try { $left = @(Get-BridgePolicyAssignments | Where-Object { [string]$_.Name -eq $name }) } catch { throw $removalError }
                            if ($left.Count -gt 0) { throw $removalError }
                        }
                        if ($missing.Value) { throw $missing.Value }
                        $removed.Add($role)
                    }
                    $removingPolicy = $true
                    Remove-RoleAssignmentPolicy -Identity $Identity @BridgeNoConfirm
                } catch {
                    # A policy that is already gone is not an error; an
                    # assignment not found on the first attempt is.
                    if (-not ($removingPolicy -and (Test-BridgeNotFound $_.Exception.Message))) {
                        # Exchange refuses a policy that mailboxes still use,
                        # and a removal can fail half way: give back the roles
                        # taken away, so its users keep their end-user rights.
                        $failure = $_.Exception.Message
                        foreach ($role in $removed) {
                            try { Invoke-BridgeRetry -Create { New-ManagementRoleAssignment -Policy $Identity -Role $role | Out-Null } }
                            catch { $failure += " The role '$role' could not be given back: $($_.Exception.Message)" }
                        }
                        throw $failure
                    }
                }
            }
            "{}"
        }
    }
} catch {
    [Console]::Error.WriteLine("RoleAssignmentPolicy $Action failed: $($_.Exception.Message)")
    exit 1
}
