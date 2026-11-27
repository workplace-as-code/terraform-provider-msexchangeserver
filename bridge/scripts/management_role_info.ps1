# management_role_info.ps1 - reads a management role, built-in or custom, and the
# cmdlets it contains. Used by the data source: management_role.ps1 refuses
# built-in roles. Empty stdout when the role does not exist.

param(
    [string]$Server                = "",
    [string]$Username              = "",
    [string]$Password              = "",

    [Parameter(Mandatory)] [string]$Name
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

. "$PSScriptRoot/auth.ps1" -Server $Server -Username $Username -Password $Password
. "$PSScriptRoot/common.ps1"

try {
    try {
        $role = Invoke-BridgeRetry { @(Get-ManagementRole -Identity $Name) | Select-Object -First 1 }
    } catch {
        if (Test-BridgeNotFound $_.Exception.Message) { exit 0 }
        throw
    }
    $cmdlets = @(Invoke-BridgeRetry { Get-ManagementRoleEntry -Identity "$($role.Name)\*" } |
        ForEach-Object { [string]$_.Name } | Sort-Object -Unique)
    # The parent can come back as "<organization>\<role>".
    $parent = @(([string](Get-BridgeProp $role "Parent" "")) -split '\\' | Where-Object { $_ })
    ConvertTo-Json -Compress -InputObject ([ordered]@{
        Name        = [string]$role.Name
        Description = [string](Get-BridgeProp $role "Description" "")
        Parent      = $(if ($parent.Count -gt 0) { $parent[-1] } else { "" })
        BuiltIn     = [bool](Test-BridgeBuiltIn "ManagementRole" $role)
        Cmdlets     = [string[]]$cmdlets
    })
} catch {
    [Console]::Error.WriteLine("management_role_info failed: $($_.Exception.Message)")
    exit 1
}
