package bridge

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// rbacAuth replaces auth.ps1 for the RBAC scripts: the cmdlets write each call
// and its bound parameters to $env:STUB_LOG. Get-RoleGroup returns the custom
// group "Paris Helpdesk" and the built-in ones, as Exchange does; a name it
// does not know is not found.
const rbacAuth = `param([string]$Server = "", [string]$Username = "", [string]$Password = "")
$BridgeRole = "Mailbox"
$BridgeNoConfirm = @{ Confirm = $false }
function Write-StubCall([string]$Verb, $Bound) {
    $parts = foreach ($k in ($Bound.Keys | Sort-Object)) {
        if ($k -eq "Identity" -or $k -eq "Name") { continue }
        $v = $Bound[$k]
        if ($null -eq $v) { "$k=<null>" } else { "$k=" + (@($v) -join ",") }
    }
    Add-Content -LiteralPath $env:STUB_LOG -Value ("$Verb " + ($parts -join " "))
}
$stubGroups = @("Organization Management", "View-Only Organization Management", "Paris Helpdesk", "Lyon Helpdesk")
function Get-RoleGroup { param([string]$Identity, $ResultSize)
    $names = @(if ($Identity) { $stubGroups | Where-Object { $_ -eq $Identity } } else { $stubGroups })
    if ($Identity -and $names.Count -eq 0) { throw "The operation couldn't be performed because object '$Identity' couldn't be found on 'DC01.contoso.com'." }
    foreach ($n in $names) {
        [pscustomobject]@{ Name = $n; Identity = $n; DisplayName = $n; Description = "stub"; RoleGroupType = "Standard" }
    }
}
function New-RoleGroup { param([string]$Name, $Description, $DisplayName)
    $script:stubGroups += $Name
    Write-StubCall "New-RoleGroup" $PSBoundParameters }
function Set-RoleGroup { param([string]$Identity, $Description, $DisplayName, [switch]$BypassSecurityGroupManagerCheck)
    Write-StubCall "Set-RoleGroup" $PSBoundParameters }
function Remove-RoleGroup { param([string]$Identity, $Confirm, [switch]$BypassSecurityGroupManagerCheck)
    Write-StubCall "Remove-RoleGroup" $PSBoundParameters }
`

// runRbacScript runs one bridge script from scripts/ with the stub auth.ps1
// and returns the calls the stub logged, stdout, stderr and whether it exited
// with 0.
func runRbacScript(t *testing.T, script string, args ...string) (calls, stdout, stderr string, ok bool) {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not installed")
	}
	dir := t.TempDir()
	for _, name := range []string{script, "common.ps1"} {
		data, err := os.ReadFile(filepath.Join("scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.ps1"), []byte(rbacAuth), 0o600); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls.log")
	cmd := exec.Command(pwsh, append([]string{"-NoProfile", "-NonInteractive", "-File", filepath.Join(dir, script)}, args...)...)
	cmd.Env = append(os.Environ(), "STUB_LOG="+log)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	runErr := cmd.Run()
	data, _ := os.ReadFile(log)
	return string(data), out.String(), errOut.String(), runErr == nil
}

func runRoleGroup(t *testing.T, action, identity, values string, props []string) (calls, stdout, stderr string, ok bool) {
	t.Helper()
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	propsJSON := `["` + strings.Join(props, `","`) + `"]`
	return runRbacScript(t, "role_group.ps1", "-Action", action, "-Noun", "RoleGroup", "-Identity", identity,
		"-Values", enc(values), "-Properties", enc(propsJSON))
}

// A built-in role group can be read, never changed: the script refuses before
// calling Set-RoleGroup, and a custom group is changed with the check on its
// managers bypassed (the account is not one of them).
func TestRoleGroupUpdateRefusesBuiltIn(t *testing.T) {
	calls, _, errOut, ok := runRoleGroup(t, "Update", "Organization Management", `{"Description":"x"}`, []string{"Description"})
	if ok {
		t.Fatal("updating a built-in role group succeeded")
	}
	if !strings.Contains(errOut, "built-in role group") || strings.Contains(calls, "Set-RoleGroup") {
		t.Errorf("stderr %q, calls %q: want a refusal without Set-RoleGroup", errOut, calls)
	}

	calls, out, errOut, ok := runRoleGroup(t, "Update", "Paris Helpdesk", `{"Description":"x"}`, []string{"Description"})
	if !ok {
		t.Fatalf("update of a custom role group failed: %s", errOut)
	}
	if strings.TrimSpace(calls) != "Set-RoleGroup BypassSecurityGroupManagerCheck=True Description=x" {
		t.Errorf("calls = %q", calls)
	}
	if got := decodeOutput(t, out); got["Name"] != "Paris Helpdesk" {
		t.Errorf("output = %v", got)
	}
}

// Removing a built-in role group is refused before Remove-RoleGroup; a custom
// one is removed with the bypass; a group that is gone is not an error.
func TestRoleGroupDelete(t *testing.T) {
	calls, _, errOut, ok := runRoleGroup(t, "Delete", "Organization Management", "", nil)
	if ok || !strings.Contains(errOut, "built-in role group") || strings.Contains(calls, "Remove-RoleGroup") {
		t.Errorf("built-in: ok %v, stderr %q, calls %q", ok, errOut, calls)
	}
	calls, _, errOut, ok = runRoleGroup(t, "Delete", "Paris Helpdesk", "", nil)
	if !ok || strings.TrimSpace(calls) != "Remove-RoleGroup BypassSecurityGroupManagerCheck=True Confirm=False" {
		t.Errorf("custom: ok %v, calls %q, stderr %q", ok, calls, errOut)
	}
	calls, out, errOut, ok := runRoleGroup(t, "Delete", "Gone", "", nil)
	if !ok || strings.Contains(calls, "Remove-RoleGroup") || strings.TrimSpace(out) != "{}" {
		t.Errorf("missing: ok %v, calls %q, out %q, stderr %q", ok, calls, out, errOut)
	}
}

// A built-in role group is read like any other (import and data source), and
// a missing one is an empty answer.
func TestRoleGroupGet(t *testing.T) {
	_, out, errOut, ok := runRoleGroup(t, "Get", "Organization Management", "", []string{"Description", "DisplayName"})
	if !ok {
		t.Fatalf("Get failed: %s", errOut)
	}
	if got := decodeOutput(t, out); got["Name"] != "Organization Management" || got["Description"] != "stub" {
		t.Errorf("output = %v", got)
	}
	_, out, _, ok = runRoleGroup(t, "Get", "Gone", "", nil)
	if !ok || strings.TrimSpace(out) != "" {
		t.Errorf("missing: ok %v, out %q, want an empty answer", ok, out)
	}
}

// Creation sends the configured values only, then reads the group back.
func TestRoleGroupCreate(t *testing.T) {
	calls, out, errOut, ok := runRoleGroup(t, "Create", "Paris Helpdesk", `{"Description":"Paris"}`, []string{"Description"})
	if !ok || strings.TrimSpace(calls) != "New-RoleGroup Description=Paris" {
		t.Errorf("ok %v, calls %q, stderr %q", ok, calls, errOut)
	}
	if got := decodeOutput(t, out); got["Name"] != "Paris Helpdesk" {
		t.Errorf("output = %v", got)
	}
}

// terraform query lists the custom role groups only: the built-in ones are
// read with the data source.
func TestListSkipsBuiltInRoleGroups(t *testing.T) {
	_, out, errOut, ok := runRbacScript(t, "list.ps1", "-Noun", "RoleGroup", "-Property", "Name")
	if !ok {
		t.Fatalf("list failed: %s", errOut)
	}
	if strings.TrimSpace(out) != `["Paris Helpdesk","Lyon Helpdesk"]` {
		t.Errorf("list = %s, want the custom role groups only", out)
	}
}

// TestBuiltInRules pins Test-BridgeBuiltIn to what the lab showed: built-in
// objects are told apart by name and by IsRootRole, assignments by their
// assignee and their delegation type.
func TestBuiltInRules(t *testing.T) {
	out := runCommon(t, `
function Get-RoleGroup { param([string]$Identity)
    if ($Identity -eq "Organization Management") { return [pscustomobject]@{ Name = $Identity } }
    if ($Identity -eq "Paris Helpdesk") { return [pscustomobject]@{ Name = $Identity } }
    throw "couldn't be found" }
function Show($label, $value) { "${label}: $value" }
Show "group-builtin" (Test-BridgeBuiltIn "RoleGroup" ([pscustomobject]@{ Name = "Organization Management" }))
Show "group-builtin-case" (Test-BridgeBuiltIn "RoleGroup" ([pscustomobject]@{ Name = "help desk" }))
Show "group-custom" (Test-BridgeBuiltIn "RoleGroup" ([pscustomobject]@{ Name = "Paris Helpdesk" }))
Show "role-root" (Test-BridgeBuiltIn "ManagementRole" ([pscustomobject]@{ Name = "Mail Recipients"; IsRootRole = $true }))
Show "role-derived-builtin" (Test-BridgeBuiltIn "ManagementRole" ([pscustomobject]@{ Name = "MyName"; IsRootRole = $false }))
Show "role-custom" (Test-BridgeBuiltIn "ManagementRole" ([pscustomobject]@{ Name = "Paris Recipients"; IsRootRole = $false }))
$a = @{ RoleAssignmentDelegationType = "Regular"; RoleAssigneeType = "RoleGroup" }
Show "assign-custom" (Test-BridgeBuiltIn "ManagementRoleAssignment" ([pscustomobject]($a + @{ Name = "x"; RoleAssigneeName = "Paris Helpdesk" })))
Show "assign-builtin-group" (Test-BridgeBuiltIn "ManagementRoleAssignment" ([pscustomobject]($a + @{ Name = "x"; RoleAssigneeName = "Organization Management" })))
Show "assign-delegating" (Test-BridgeBuiltIn "ManagementRoleAssignment" ([pscustomobject]@{ Name = "x"; RoleAssignmentDelegationType = "DelegatingOrgWide"; RoleAssigneeType = "RoleGroup"; RoleAssigneeName = "Paris Helpdesk" }))
Show "assign-policy" (Test-BridgeBuiltIn "ManagementRoleAssignment" ([pscustomobject]@{ Name = "x"; RoleAssignmentDelegationType = "Regular"; RoleAssigneeType = "RoleAssignmentPolicy"; RoleAssigneeName = "p" }))
Show "assign-user" (Test-BridgeBuiltIn "ManagementRoleAssignment" ([pscustomobject]@{ Name = "x"; RoleAssignmentDelegationType = "Regular"; RoleAssigneeType = "User"; RoleAssigneeName = "u" }))
Show "assign-gone-group" (Test-BridgeBuiltIn "ManagementRoleAssignment" ([pscustomobject]($a + @{ Name = "x"; RoleAssigneeName = "Gone" })))
Show "policy-default" (Test-BridgeBuiltIn "RoleAssignmentPolicy" ([pscustomobject]@{ Name = "Default Role Assignment Policy" }))
Show "policy-custom" (Test-BridgeBuiltIn "RoleAssignmentPolicy" ([pscustomobject]@{ Name = "Paris Policy" }))
Show "scope" (Test-BridgeBuiltIn "ManagementScope" ([pscustomobject]@{ Name = "Paris recipients" }))
`)
	want := map[string]string{
		"group-builtin": "True", "group-builtin-case": "True", "group-custom": "False",
		"role-root": "True", "role-derived-builtin": "True", "role-custom": "False",
		"assign-custom": "False", "assign-builtin-group": "True", "assign-delegating": "True",
		"assign-policy": "True", "assign-user": "True", "assign-gone-group": "True",
		"policy-default": "True", "policy-custom": "False", "scope": "False",
	}
	for label, value := range want {
		if !strings.Contains(out, label+": "+value+"\n") {
			t.Errorf("want %s: %s in:\n%s", label, value, out)
		}
	}
}

// roleAuth replaces auth.ps1 for the management role scripts: fake role
// cmdlets keep their state in global variables, so that one driver script can
// run the bridge script several times in the same process. Remove- cmdlets
// fail without -Confirm:$false, as an Import-PSSession proxy would prompt.
const roleAuth = `param([string]$Server = "", [string]$Username = "", [string]$Password = "")
$BridgeRole = "Mailbox"
$BridgeNoConfirm = @{ Confirm = $false }
function global:Start-Sleep { param([int]$Seconds) }
if (-not (Get-Variable -Scope Global -Name Roles -ErrorAction SilentlyContinue)) {
    $global:Calls = [System.Collections.Generic.List[string]]::new()
    $global:Lag = 0
    $global:Roles = @{
        "Mail Recipients" = [pscustomobject]@{ Name = "Mail Recipients"; Parent = ""; IsRootRole = $true; Description = "Built in" }
        "MyName"          = [pscustomobject]@{ Name = "MyName"; Parent = "Contoso\MyBaseOptions"; IsRootRole = $false; Description = "" }
    }
    $global:Entries = @{
        "Mail Recipients" = [ordered]@{
            "Get-Mailbox" = @("Identity", "ResultSize"); "Get-Recipient" = @("Identity")
            "Get-User" = @("Identity"); "Set-User" = @("Department", "Identity", "MobilePhone", "Phone")
        }
        "MyName" = [ordered]@{ "Get-Mailbox" = @("Identity") }
    }
}
function global:Get-ManagementRole {
    param($Identity)
    if (-not $Identity) { return @($global:Roles.Values) }
    if ($global:Lag -gt 0 -and $global:Roles.ContainsKey($Identity) -and -not $global:Roles[$Identity].IsRootRole) {
        $global:Lag--
        throw "The operation couldn't be performed because object '$Identity' couldn't be found on 'DC02.contoso.com'."
    }
    if (-not $global:Roles.ContainsKey($Identity)) { throw "The operation couldn't be performed because object '$Identity' couldn't be found on 'DC01.contoso.com'." }
    # Exchange returns the parent as the role name, or with the organization in front.
    $r = $global:Roles[$Identity]
    if ($r.Parent -and $r.Parent -notmatch '\\') { $r = $r.PSObject.Copy(); $r.Parent = "Contoso\$($r.Parent)" }
    $r
}
function global:Get-ManagementRoleEntry {
    param($Identity)
    $role = $Identity -replace '\\\*$', ''
    if (-not $global:Entries.ContainsKey($role)) { throw "The operation couldn't be performed because object '$role' couldn't be found." }
    foreach ($k in $global:Entries[$role].Keys) {
        [pscustomobject]@{ Name = $k; Role = $role; Parameters = [string[]]$global:Entries[$role][$k] }
    }
}
function global:New-ManagementRole {
    param($Name, $Parent, [string[]]$EnabledCmdlets, $Description)
    $global:Calls.Add("New $Name Parent=$Parent EnabledCmdlets=$($EnabledCmdlets -join ',') Description=$Description")
    $global:Roles[$Name] = [pscustomobject]@{ Name = $Name; Parent = $Parent; IsRootRole = $false; Description = "$Description" }
    $global:Entries[$Name] = [ordered]@{}
    foreach ($c in $EnabledCmdlets) { $global:Entries[$Name][$c] = $global:Entries[$Parent][$c] }
}
function global:Remove-ManagementRole {
    param($Identity, $Confirm)
    if ($Confirm -ne $false) { throw "Remove-ManagementRole asked for a confirmation" }
    $global:Calls.Add("RemoveRole $Identity"); $global:Roles.Remove($Identity)
}
function global:Add-ManagementRoleEntry {
    param($Identity)
    $global:Calls.Add("Add $Identity")
    $role, $cmdlet = $Identity -split '\\'
    $global:Entries[$role][$cmdlet] = $global:Entries[$global:Roles[$role].Parent][$cmdlet]
}
function global:Remove-ManagementRoleEntry {
    param($Identity, $Confirm)
    if ($Confirm -ne $false) { throw "Remove-ManagementRoleEntry asked for a confirmation" }
    $global:Calls.Add("Remove $Identity")
    $role, $cmdlet = $Identity -split '\\'
    $global:Entries[$role].Remove($cmdlet)
}
function global:Set-ManagementRoleEntry {
    param($Identity, [string[]]$Parameters)
    $global:Calls.Add("SetEntry $Identity $(($Parameters | Sort-Object) -join ',')")
    $role, $cmdlet = $Identity -split '\\'
    $global:Entries[$role][$cmdlet] = $Parameters
}
`

// roleDriver defines Step, which runs a bridge script and prints its output
// and the cmdlets it called, then the steps of one test.
const roleDriver = `$ErrorActionPreference = "Continue"
. "$PSScriptRoot/auth.ps1"
function ConvertTo-B64($Object) {
    [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes((ConvertTo-Json -Compress -Depth 4 -InputObject $Object)))
}
function Step($Label, $Script, $Action, $Identity, $Values) {
    $global:Calls.Clear()
    $args2 = @{ Action = $Action; Identity = $Identity }
    if ($null -ne $Values) { $args2["Values"] = ConvertTo-B64 $Values }
    $out = & "$PSScriptRoot/$Script" @args2 2>&1
    "${Label}: $out"
    "$Label calls: $($global:Calls -join '; ')"
}
function Info($Label, $Name) {
    $global:Calls.Clear()
    $out = & "$PSScriptRoot/management_role_info.ps1" -Name $Name 2>&1
    "${Label}: [$out]"
}
`

// runRoleScripts runs the steps of body against management_role.ps1 and
// management_role_info.ps1 with the fake role cmdlets, and returns what they
// printed.
func runRoleScripts(t *testing.T, body string) string {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not installed")
	}
	dir := t.TempDir()
	for _, name := range []string{"management_role.ps1", "management_role_info.ps1", "list.ps1", "common.ps1"} {
		data, err := os.ReadFile(filepath.Join("scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{"auth.ps1": roleAuth, "driver.ps1": roleDriver + body} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-File", filepath.Join(dir, "driver.ps1")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

func expectLines(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// The role entries match the configuration with the fewest calls, the case of
// a cmdlet never causes a change, a parameter or a cmdlet the parent does not
// have is refused before the role is created, and the parent comes back as a
// role name whatever Exchange puts in front of it.
func TestManagementRoleScript(t *testing.T) {
	out := runRoleScripts(t, `
Step "create" management_role.ps1 Create TF-CI-Role @{ Parent = "Mail Recipients"; Description = "d"; Cmdlets = @("Get-Mailbox", "Set-User")
    CmdletParameters = @{ "Set-User" = @("Identity", "Phone") } }
Step "update" management_role.ps1 Update TF-CI-Role @{ Parent = "Mail Recipients"; Cmdlets = @("get-mailbox", "Get-User"); CmdletParameters = @{} }
Step "restrict" management_role.ps1 Update TF-CI-Role @{ Parent = "Mail Recipients"; Cmdlets = @("Get-Mailbox", "Get-User", "Set-User")
    CmdletParameters = @{ "Set-User" = @("Identity", "Phone") } }
Step "unrestrict" management_role.ps1 Update TF-CI-Role @{ Parent = "Mail Recipients"; Cmdlets = @("Get-Mailbox", "Get-User", "Set-User"); CmdletParameters = @{} }
Step "delete" management_role.ps1 Delete TF-CI-Role $null
Step "notinparent" management_role.ps1 Create TF-CI-Role2 @{ Parent = "Mail Recipients"; Cmdlets = @("New-Mailbox"); CmdletParameters = @{} }
Step "badparam" management_role.ps1 Create TF-CI-Role2 @{ Parent = "Mail Recipients"; Cmdlets = @("Set-User"); CmdletParameters = @{ "Set-User" = @("Identity", "Bogus") } }
Step "gone" management_role.ps1 Delete TF-CI-Role2 $null
`)
	expectLines(t, out,
		"create calls: New TF-CI-Role Parent=Mail Recipients EnabledCmdlets=Get-Mailbox,Set-User Description=d; "+
			`SetEntry TF-CI-Role\Set-User Identity,Phone`,
		`"Cmdlets":["Get-Mailbox","Set-User"]`,
		`"Parent":"Mail Recipients"`,
		`"CmdletParameters":{"Set-User":["Identity","Phone"]}`,
		`update calls: Add TF-CI-Role\Get-User; Remove TF-CI-Role\Set-User`,
		`"Cmdlets":["Get-Mailbox","Get-User"]`,
		`restrict calls: Add TF-CI-Role\Set-User; SetEntry TF-CI-Role\Set-User Identity,Phone`,
		`unrestrict calls: SetEntry TF-CI-Role\Set-User Department,Identity,MobilePhone,Phone`,
		"delete calls: RemoveRole TF-CI-Role",
		"New-Mailbox is not in the parent role Mail Recipients",
		"notinparent calls: \n",
		"Set-User in the parent role has no parameter Bogus",
		"badparam calls: \n",
		"gone: {}",
		"gone calls: \n",
	)
}

// A role that a second domain controller does not know yet is waited for: the
// entries are read once the role is readable.
func TestManagementRoleCreateWaitsForReplication(t *testing.T) {
	out := runRoleScripts(t, `
$global:Lag = 2
Step "create" management_role.ps1 Create TF-CI-Role @{ Parent = "Mail Recipients"; Cmdlets = @("Get-Mailbox"); CmdletParameters = @{} }
`)
	expectLines(t, out, `"Name":"TF-CI-Role"`, `"Cmdlets":["Get-Mailbox"]`)
	if strings.Contains(out, "create: ") && strings.Contains(out, "failed") {
		t.Errorf("creation failed on a lagging domain controller:\n%s", out)
	}
}

// A built-in role is read by the data source, never managed: import (Get) of a
// root role fails with a message that names the data source, and a derived
// built-in role such as MyName can be neither changed nor removed.
func TestManagementRoleRefusesRootRole(t *testing.T) {
	out := runRoleScripts(t, `
Step "root" management_role.ps1 Get "Mail Recipients" $null
Step "derived" management_role.ps1 Get MyName $null
Step "update-root" management_role.ps1 Update "Mail Recipients" @{ Parent = "Mail Recipients"; Cmdlets = @("Get-Mailbox"); CmdletParameters = @{} }
Step "delete-root" management_role.ps1 Delete "Mail Recipients" $null
Step "delete-derived" management_role.ps1 Delete MyName $null
Step "missing" management_role.ps1 Get Nope $null
Info "info-root" "Mail Recipients"
Info "info-derived" MyName
Info "info-missing" Nope
`)
	expectLines(t, out,
		"ManagementRole Get failed: Mail Recipients is a built-in role: only custom roles can be managed; "+
			"read it with the msexchangeserver_management_role data source.",
		"ManagementRole Get failed: MyName is a built-in role",
		"ManagementRole Update failed: Mail Recipients is a built-in role",
		"ManagementRole Delete failed: MyName is a built-in role",
		"update-root calls: \n", "delete-root calls: \n", "delete-derived calls: \n",
		"ManagementRole Delete failed: Mail Recipients is a built-in role",
		"missing: \n",
		`info-root: [{"Name":"Mail Recipients","Description":"Built in","Parent":"","BuiltIn":true,"Cmdlets":["Get-Mailbox","Get-Recipient","Get-User","Set-User"]}]`,
		`info-derived: [{"Name":"MyName","Description":"","Parent":"MyBaseOptions","BuiltIn":true,"Cmdlets":["Get-Mailbox"]}]`,
		"info-missing: []",
	)
}

// terraform query lists the custom roles only: root roles and the derived
// built-in ones are read with the data source.
func TestListSkipsBuiltInRoles(t *testing.T) {
	out := runRoleScripts(t, `
$global:Roles["TF-CI-Role"] = [pscustomobject]@{ Name = "TF-CI-Role"; Parent = "Mail Recipients"; IsRootRole = $false; Description = "" }
"list: " + (& "$PSScriptRoot/list.ps1" -Noun ManagementRole -Property Name 2>&1)
`)
	expectLines(t, out, `list: ["TF-CI-Role"]`)
}
