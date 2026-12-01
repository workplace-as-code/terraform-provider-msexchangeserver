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

// assignmentAuth replaces auth.ps1 for management_role_assignment.ps1: fake
// cmdlets keep the assignments in global variables. They follow what the lab
// showed (Task 0): the scope kind is read back in RecipientWriteScope and
// ConfigWriteScope, the scope itself in CustomRecipientWriteScope and
// CustomConfigWriteScope, and a Set- of one kind replaces the other. That an
// exclusive scope reads back the same way is an assumption until the lab run.
const assignmentAuth = `param([string]$Server = "", [string]$Username = "", [string]$Password = "")
$BridgeRole = "Mailbox"
$BridgeNoConfirm = @{ Confirm = $false }
function global:Start-Sleep { param([int]$Seconds) }
if (-not (Get-Variable -Scope Global -Name Assignments -ErrorAction SilentlyContinue)) {
    $global:Calls = [System.Collections.Generic.List[string]]::new()
    $global:Lag = 0
    $global:FailSet = $false
    function global:New-StubAssignment($Name, $Role, $Group, $Type, $Delegation) {
        [pscustomobject]@{ Name = $Name; Role = $Role; RoleAssigneeName = $Group; RoleAssigneeType = $Type
            RoleAssignmentDelegationType = $Delegation; CustomRecipientWriteScope = ""; CustomConfigWriteScope = ""
            RecipientWriteScope = "Organization"; ConfigWriteScope = "None"; Enabled = $true }
    }
    $global:Assignments = [ordered]@{}
    foreach ($a in @(
        (New-StubAssignment "Mail Recipients-Organization Management" "Mail Recipients" "Organization Management" "RoleGroup" "Regular"),
        (New-StubAssignment "Mail Recipients-Paris Helpdesk" "Mail Recipients" "Paris Helpdesk" "RoleGroup" "Regular"),
        (New-StubAssignment "Mail Recipients-Paris Helpdesk-Delegating" "Mail Recipients" "Paris Helpdesk" "RoleGroup" "DelegatingOrgWide"),
        (New-StubAssignment "MyBaseOptions-Default Role Assignment Policy" "MyBaseOptions" "Default Role Assignment Policy" "RoleAssignmentPolicy" "Regular"))) {
        $global:Assignments[$a.Name] = $a
    }
}
$global:Groups = @("Organization Management", "Paris Helpdesk")
$global:Roles = @("Mail Recipients", "Databases", "TF-CI-Role")
$global:Scopes = @("Paris recipients", "Paris exclusive", "Paris servers", "Paris databases")
function global:Get-RoleGroup { param([string]$Identity)
    if ($global:Lag -gt 0 -and $Identity -eq "Lagging Group") { $global:Lag--; throw "The operation couldn't be performed because object '$Identity' couldn't be found on 'DC02.contoso.com'." }
    if ($Identity -eq "Lagging Group") { return [pscustomobject]@{ Name = $Identity } }
    if ($global:Groups -notcontains $Identity) { throw "The operation couldn't be performed because object '$Identity' couldn't be found on 'DC01.contoso.com'." }
    [pscustomobject]@{ Name = $Identity }
}
function global:Get-ManagementRole { param([string]$Identity)
    if ($global:Roles -notcontains $Identity) { throw "The operation couldn't be performed because object '$Identity' couldn't be found." }
    [pscustomobject]@{ Name = $Identity }
}
function global:Get-ManagementScope { param([string]$Identity)
    if ($global:Scopes -notcontains $Identity) { throw "The operation couldn't be performed because object '$Identity' couldn't be found." }
    [pscustomobject]@{ Name = $Identity }
}
function global:Get-ManagementRoleAssignment { param([string]$Identity, $ResultSize)
    if (-not $Identity) { return @($global:Assignments.Values) }
    if (-not $global:Assignments.Contains($Identity)) { throw "The operation couldn't be performed because object '$Identity' couldn't be found on 'DC01.contoso.com'." }
    $global:Assignments[$Identity]
}
function global:Set-StubScopes($A, $Bound) {
    foreach ($k in @("CustomRecipientWriteScope", "ExclusiveRecipientWriteScope", "RecipientOrganizationalUnitScope")) {
        if (-not $Bound.ContainsKey($k)) { continue }
        $kinds = @{ CustomRecipientWriteScope = "CustomRecipientScope"; ExclusiveRecipientWriteScope = "ExclusiveRecipientScope"; RecipientOrganizationalUnitScope = "OU" }
        $A.RecipientWriteScope = $kinds[$k]; $A.CustomRecipientWriteScope = [string]$Bound[$k]
    }
    if ($Bound.ContainsKey("RecipientRelativeWriteScope")) { $A.RecipientWriteScope = [string]$Bound["RecipientRelativeWriteScope"]; $A.CustomRecipientWriteScope = "" }
    foreach ($k in @("CustomConfigWriteScope", "ExclusiveConfigWriteScope")) {
        if (-not $Bound.ContainsKey($k)) { continue }
        if ($null -eq $Bound[$k]) { $A.ConfigWriteScope = "None"; $A.CustomConfigWriteScope = ""; continue }
        $A.ConfigWriteScope = if ($k -eq "CustomConfigWriteScope") { "CustomConfigScope" } else { "ExclusiveConfigScope" }
        $A.CustomConfigWriteScope = [string]$Bound[$k]
    }
}
function global:Format-StubCall($Verb, $Bound) {
    $parts = foreach ($k in ($Bound.Keys | Sort-Object)) {
        if ($k -in "Identity", "Confirm") { continue }
        "$k=" + $(if ($null -eq $Bound[$k]) { "<null>" } else { [string]$Bound[$k] })
    }
    $global:Calls.Add("$Verb " + ($parts -join " "))
}
function global:New-ManagementRoleAssignment { param($Role, $SecurityGroup, $Name, $CustomRecipientWriteScope, $ExclusiveRecipientWriteScope,
        $RecipientOrganizationalUnitScope, $RecipientRelativeWriteScope, $CustomConfigWriteScope, $ExclusiveConfigWriteScope)
    Format-StubCall "New" $PSBoundParameters
    $n = if ($Name) { $Name } else { "$Role-$SecurityGroup" }
    $a = New-StubAssignment $n $Role $SecurityGroup "RoleGroup" "Regular"
    Set-StubScopes $a $PSBoundParameters
    $global:Assignments[$n] = $a
    $a
}
function global:Set-ManagementRoleAssignment { param($Identity, $Enabled, $CustomRecipientWriteScope, $ExclusiveRecipientWriteScope,
        $RecipientOrganizationalUnitScope, $RecipientRelativeWriteScope, $CustomConfigWriteScope, $ExclusiveConfigWriteScope)
    Format-StubCall "Set" $PSBoundParameters
    if ($global:FailSet) { throw "The operation couldn't be performed: Set-ManagementRoleAssignment failed on 'DC01.contoso.com'." }
    $a = $global:Assignments[$Identity]
    if ($PSBoundParameters.ContainsKey("Enabled")) { $a.Enabled = [bool]$Enabled }
    Set-StubScopes $a $PSBoundParameters
}
function global:Remove-ManagementRoleAssignment { param($Identity, $Confirm)
    if ($Confirm -ne $false) { throw "Remove-ManagementRoleAssignment asked for a confirmation" }
    $global:Calls.Add("Remove $Identity")
    $global:Assignments.Remove($Identity)
}
`

// runAssignmentScripts runs the steps of body against
// management_role_assignment.ps1 and list.ps1 with the fake cmdlets.
func runAssignmentScripts(t *testing.T, body string) string {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not installed")
	}
	dir := t.TempDir()
	for _, name := range []string{"management_role_assignment.ps1", "list.ps1", "common.ps1"} {
		data, err := os.ReadFile(filepath.Join("scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{"auth.ps1": assignmentAuth, "driver.ps1": roleDriver + body} {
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

// A destroy must never remove a role from a built-in role group: the script
// refuses before Remove-ManagementRoleAssignment, whatever the state says. The
// same goes for an update, for a delegating assignment and for an assignment of
// a policy. A custom group's assignment is removed, a missing one is not an
// error.
func TestAssignmentDeleteRefusesBuiltInGroup(t *testing.T) {
	out := runAssignmentScripts(t, `
Step "builtin" management_role_assignment.ps1 Delete "Mail Recipients-Organization Management" $null
Step "update-builtin" management_role_assignment.ps1 Update "Mail Recipients-Organization Management" @{ Role = "Mail Recipients"; RoleGroup = "Organization Management"; Enabled = $false }
Step "delegating" management_role_assignment.ps1 Delete "Mail Recipients-Paris Helpdesk-Delegating" $null
Step "policy" management_role_assignment.ps1 Delete "MyBaseOptions-Default Role Assignment Policy" $null
Step "custom" management_role_assignment.ps1 Delete "Mail Recipients-Paris Helpdesk" $null
Step "gone" management_role_assignment.ps1 Delete "Nope" $null
`)
	expectLines(t, out,
		"ManagementRoleAssignment Delete failed: Mail Recipients-Organization Management belongs to the built-in role group "+
			"Organization Management: it can be read, not changed.",
		"builtin calls: \n",
		"ManagementRoleAssignment Update failed: Mail Recipients-Organization Management belongs to the built-in role group",
		"update-builtin calls: \n",
		"ManagementRoleAssignment Delete failed: Mail Recipients-Paris Helpdesk-Delegating is not a regular assignment",
		"delegating calls: \n",
		"ManagementRoleAssignment Delete failed: MyBaseOptions-Default Role Assignment Policy is not a regular assignment",
		"policy calls: \n",
		"custom: {}", "custom calls: Remove Mail Recipients-Paris Helpdesk\n",
		"gone: {}", "gone calls: \n",
	)
}

// A role goes to a role group that exists and is not built in: Exchange would
// accept a user or a security group for -SecurityGroup, so the script checks
// with Get-RoleGroup before New-ManagementRoleAssignment.
func TestAssignmentCreateRefusesNonRoleGroup(t *testing.T) {
	out := runAssignmentScripts(t, `
Step "notgroup" management_role_assignment.ps1 Create "" @{ Role = "Mail Recipients"; RoleGroup = "Domain Admins" }
Step "builtin" management_role_assignment.ps1 Create "" @{ Role = "Mail Recipients"; RoleGroup = "Organization Management" }
`)
	expectLines(t, out,
		"ManagementRoleAssignment Create failed: 'Domain Admins' is not a role group: roles are assigned to role groups only.",
		"notgroup calls: \n",
		"ManagementRoleAssignment Create failed: 'Organization Management' is a built-in role group: "+
			"roles are assigned to custom role groups only.",
		"builtin calls: \n",
	)
}

// The script sends the configured scopes only, names the assignment when asked,
// reads back each scope in its own field, and on update changes what differs:
// a swap of scope kind is one Set-, removing every recipient scope gives back
// the Organization scope, removing the configuration scope sends $null.
func TestAssignmentScript(t *testing.T) {
	out := runAssignmentScripts(t, `
Step "create" management_role_assignment.ps1 Create "" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; CustomRecipientWriteScope = "Paris recipients"
    CustomConfigWriteScope = "Paris servers"; ExclusiveRecipientWriteScope = ""; Enabled = $true }
Step "same" management_role_assignment.ps1 Update "Databases-Paris Helpdesk" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; CustomRecipientWriteScope = "paris recipients"
    CustomConfigWriteScope = "Paris servers"; Enabled = $true }
Step "swap" management_role_assignment.ps1 Update "Databases-Paris Helpdesk" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; ExclusiveRecipientWriteScope = "Paris exclusive"
    ExclusiveConfigWriteScope = "Paris databases"; Enabled = $false }
Step "ou" management_role_assignment.ps1 Update "Databases-Paris Helpdesk" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; RecipientOrganizationalUnitScope = "contoso.com/Paris"
    ExclusiveConfigWriteScope = "Paris databases"; Enabled = $false }
Step "none" management_role_assignment.ps1 Update "Databases-Paris Helpdesk" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; Enabled = $true }
Step "relative" management_role_assignment.ps1 Update "Databases-Paris Helpdesk" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; RecipientRelativeWriteScope = "Self"
    Enabled = $true }
Step "named" management_role_assignment.ps1 Create "" @{ Role = "Mail Recipients"; RoleGroup = "Paris Helpdesk"; Name = "Paris phones"; Enabled = $false }
Step "get" management_role_assignment.ps1 Get "Databases-Paris Helpdesk" $null
Step "missing" management_role_assignment.ps1 Get "Nope" $null
`)
	expectLines(t, out,
		"create calls: New CustomConfigWriteScope=Paris servers CustomRecipientWriteScope=Paris recipients Role=Databases SecurityGroup=Paris Helpdesk\n",
		`"RoleGroup":"Paris Helpdesk"`, `"CustomRecipientWriteScope":"Paris recipients"`, `"CustomConfigWriteScope":"Paris servers"`,
		`"RecipientRelativeWriteScope":""`,
		"same calls: \n",
		"swap calls: Set ExclusiveRecipientWriteScope=Paris exclusive; Set ExclusiveConfigWriteScope=Paris databases; Set Enabled=False\n",
		`"ExclusiveRecipientWriteScope":"Paris exclusive"`, `"ExclusiveConfigWriteScope":"Paris databases"`,
		"ou calls: Set RecipientOrganizationalUnitScope=contoso.com/Paris\n",
		"none calls: Set RecipientRelativeWriteScope=Organization; Set ExclusiveConfigWriteScope=<null>; Set Enabled=True\n",
		"relative calls: Set RecipientRelativeWriteScope=Self\n",
		"named calls: New Name=Paris phones Role=Mail Recipients SecurityGroup=Paris Helpdesk; Set Enabled=False\n",
		`"Name":"Paris phones"`, `"Enabled":false`,
		"missing: \n",
	)
}

// An update that changes both scope families is one Set- per family, then one
// for Enabled: Exchange's parameter sets do not take every recipient and
// configuration scope parameter together (Learn, set-managementroleassignment:
// -ExclusiveConfigWriteScope is in the ExclusiveScope set only,
// -CustomConfigWriteScope is not). Removing the configuration scope is its own
// call too.
func TestAssignmentUpdateOneSetPerFamily(t *testing.T) {
	out := runAssignmentScripts(t, `
Step "create" management_role_assignment.ps1 Create "" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; CustomRecipientWriteScope = "Paris recipients"
    ExclusiveConfigWriteScope = "Paris databases"; Enabled = $true }
Step "both" management_role_assignment.ps1 Update "Databases-Paris Helpdesk" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; ExclusiveRecipientWriteScope = "Paris exclusive"
    CustomConfigWriteScope = "Paris servers"; Enabled = $true }
Step "remove" management_role_assignment.ps1 Update "Databases-Paris Helpdesk" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; CustomRecipientWriteScope = "Paris recipients"
    Enabled = $false }
`)
	expectLines(t, out,
		"both calls: Set ExclusiveRecipientWriteScope=Paris exclusive; Set CustomConfigWriteScope=Paris servers\n",
		"remove calls: Set CustomRecipientWriteScope=Paris recipients; Set CustomConfigWriteScope=<null>; Set Enabled=False\n",
	)
}

// An assignment created disabled is made in two calls. When the second one
// fails, the first would stay enabled and outside the state: the next apply
// would fail on the duplicate name. The script removes it.
func TestAssignmentCreateDisabledRemovesOnFailure(t *testing.T) {
	out := runAssignmentScripts(t, `
$global:FailSet = $true
Step "create" management_role_assignment.ps1 Create "" @{ Role = "Databases"; RoleGroup = "Paris Helpdesk"; Enabled = $false }
"left: " + $global:Assignments.Contains("Databases-Paris Helpdesk")
`)
	expectLines(t, out,
		"ManagementRoleAssignment Create failed: The operation couldn't be performed: Set-ManagementRoleAssignment failed",
		"create calls: New Role=Databases SecurityGroup=Paris Helpdesk; Set Enabled=False; Remove Databases-Paris Helpdesk\n",
		"left: False",
	)
}

// A role group created in the same run may not be on the domain controller
// Exchange reads from yet: the script waits for it.
func TestAssignmentCreateWaitsForTheRoleGroup(t *testing.T) {
	out := runAssignmentScripts(t, `
$global:Lag = 2
Step "create" management_role_assignment.ps1 Create "" @{ Role = "Mail Recipients"; RoleGroup = "Lagging Group" }
`)
	expectLines(t, out, "create calls: New Role=Mail Recipients SecurityGroup=Lagging Group\n", `"Name":"Mail Recipients-Lagging Group"`)
}

// Any assignment can be read (data source, import): the role group is empty
// for an assignment that does not go to a role group.
func TestAssignmentGetReadsAnyAssignment(t *testing.T) {
	out := runAssignmentScripts(t, `
Step "builtin" management_role_assignment.ps1 Get "Mail Recipients-Organization Management" $null
Step "policy" management_role_assignment.ps1 Get "MyBaseOptions-Default Role Assignment Policy" $null
`)
	expectLines(t, out, `"RoleGroup":"Organization Management"`, `"Role":"MyBaseOptions","RoleGroup":""`)
}

// terraform query lists the regular assignments of custom role groups: the
// built-in ones are read with the data source.
func TestListSkipsBuiltInAssignments(t *testing.T) {
	out := runAssignmentScripts(t, `
"list: " + (& "$PSScriptRoot/list.ps1" -Noun ManagementRoleAssignment -Property Name 2>&1)
`)
	expectLines(t, out, `list: ["Mail Recipients-Paris Helpdesk"]`)
}

// policyAuth replaces auth.ps1 for role_assignment_policy.ps1: three policies
// (the built-in default, a custom one whose roles Exchange writes as
// "\<role>", and a custom one somebody made the default outside Terraform) and
// the assignments that give them their roles. Like Exchange,
// Remove-RoleAssignmentPolicy refuses a policy that still has assignments.
// The removal of an assignment can time out, before or after Exchange did it,
// and the removal of an assignment that is gone answers the "not found" text of
// Exchange Server, which also says "try again".
const policyAuth = `param([string]$Server = "", [string]$Username = "", [string]$Password = "")
$BridgeRole = "Mailbox"
$BridgeNoConfirm = @{ Confirm = $false }
function global:Start-Sleep { param([int]$Seconds) }
if (-not (Get-Variable -Scope Global -Name Policies -ErrorAction SilentlyContinue)) {
    $global:Calls = [System.Collections.Generic.List[string]]::new()
    function global:Add-StubPolicy($Name, $IsDefault, $Slash, [string[]]$Roles) {
        $global:Policies[$Name] = [pscustomobject]@{ Name = $Name; Description = "stub"; IsDefault = $IsDefault; Slash = $Slash }
        foreach ($r in $Roles) { Add-StubAssignment $Name $r }
    }
    function global:Add-StubAssignment($Policy, $Role) {
        $n = "$Role-$Policy"
        $global:Assignments[$n] = [pscustomobject]@{ Name = $n; Role = $Role; RoleAssigneeName = $Policy; RoleAssigneeType = "RoleAssignmentPolicy" }
    }
    function global:Reset-Stub {
        $global:FailRemovePolicy = $false
        $global:FailNewAssignment = ""
        $global:FailRemoveAssignment = ""
        $global:TimeoutAssignment = ""
        $global:TimeoutAfterRemoval = $false
        $global:TimeoutEvery = $false
        $global:Timeouts = 0
        $global:MissingAssignment = ""
        $global:Tries = 0
        $global:FailReadAfterTimeout = ""
        $global:Policies = [ordered]@{}
        $global:Assignments = [ordered]@{}
        Add-StubPolicy "Default Role Assignment Policy" $true $false @("MyBaseOptions", "MyContactInformation")
        Add-StubPolicy "Paris Users" $false $true @("MyBaseOptions", "MyContactInformation")
        Add-StubPolicy "Lyon Users" $true $false @("MyBaseOptions")
    }
    Reset-Stub
}
function global:Format-StubCall($Verb, $Bound) {
    $parts = foreach ($k in ($Bound.Keys | Sort-Object)) {
        if ($k -in "Identity", "Confirm") { continue }
        "$k=" + $(if ($null -eq $Bound[$k]) { "<null>" } else { @($Bound[$k]) -join "," })
    }
    $global:Calls.Add("$Verb " + ($parts -join " "))
}
function global:Get-RoleAssignmentPolicy { param($Identity, $ResultSize)
    $found = @($global:Policies.Values | Where-Object { -not $Identity -or $_.Name -eq $Identity })
    if ($Identity -and $found.Count -eq 0) { throw "The operation couldn't be performed because object '$Identity' couldn't be found on 'DC01.contoso.com'." }
    foreach ($p in $found) {
        $roles = @($global:Assignments.Values | Where-Object { $_.RoleAssigneeName -eq $p.Name } | ForEach-Object { if ($p.Slash) { "\" + $_.Role } else { $_.Role } })
        [pscustomobject]@{ Name = $p.Name; Description = $p.Description; IsDefault = $p.IsDefault; AssignedRoles = $roles }
    }
}
function global:New-RoleAssignmentPolicy { param($Name, $Description, [string[]]$Roles)
    Format-StubCall "NewPolicy" $PSBoundParameters
    $d = if ($PSBoundParameters.ContainsKey("Description")) { $Description } else { "" }
    $global:Policies[$Name] = [pscustomobject]@{ Name = $Name; Description = $d; IsDefault = $false; Slash = $false }
    foreach ($r in $Roles) { Add-StubAssignment $Name $r }
}
function global:Set-RoleAssignmentPolicy { param($Identity, $Description)
    Format-StubCall "SetPolicy" $PSBoundParameters
    $global:Policies[$Identity].Description = $Description
}
function global:Remove-RoleAssignmentPolicy { param($Identity, $Confirm)
    if ($Confirm -ne $false) { throw "Remove-RoleAssignmentPolicy asked for a confirmation" }
    if (@($global:Assignments.Values | Where-Object { $_.RoleAssigneeName -eq $Identity }).Count -gt 0) {
        throw "The role assignment policy $Identity can't be removed: it must have at least one role assignment removed first."
    }
    if ($global:FailRemovePolicy) { throw "The role assignment policy $Identity can't be removed because it is assigned to mailboxes." }
    $global:Calls.Add("RemovePolicy $Identity")
    $global:Policies.Remove($Identity)
}
function global:Get-ManagementRoleAssignment { param($RoleAssignee, $Role, $ResultSize)
    if ($global:FailReadAfterTimeout -and $global:Timeouts -gt 0) { throw $global:FailReadAfterTimeout }
    @($global:Assignments.Values | Where-Object { (-not $RoleAssignee -or $_.RoleAssigneeName -eq $RoleAssignee) -and (-not $Role -or $_.Role -eq $Role) })
}
function global:New-ManagementRoleAssignment { param($Policy, $Role)
    Format-StubCall "NewAssignment" $PSBoundParameters
    if ($global:FailNewAssignment -eq $Role) { throw "New-ManagementRoleAssignment failed for $Role." }
    Add-StubAssignment $Policy $Role
}
function global:Remove-ManagementRoleAssignment { param($Identity, $Confirm)
    if ($Confirm -ne $false) { throw "Remove-ManagementRoleAssignment asked for a confirmation" }
    if ($Identity -in $global:TimeoutAssignment, $global:MissingAssignment) { $global:Tries++ }
    if ($Identity -eq $global:TimeoutAssignment -and ($global:TimeoutEvery -or $global:Timeouts -eq 0)) {
        $global:Timeouts++
        if ($global:TimeoutAfterRemoval -and $global:Assignments.Contains($Identity)) {
            $global:Calls.Add("RemoveAssignment $Identity")
            $global:Assignments.Remove($Identity)
        }
        throw "The operation has timed out."
    }
    if ($Identity -eq $global:MissingAssignment -or -not $global:Assignments.Contains($Identity)) {
        throw "The operation couldn't be performed because object '$Identity' couldn't be found on 'DC01.contoso.com'. " +
            "Verify the name of the management role assignment and try again. You can retrieve the name of the role " +
            "assignment using the Get-ManagementRoleAssignment cmdlet."
    }
    if ($global:FailRemoveAssignment -eq $Identity) { throw "Remove-ManagementRoleAssignment failed for $Identity." }
    $global:Calls.Add("RemoveAssignment $Identity")
    $global:Assignments.Remove($Identity)
}
`

// runPolicyScripts runs the steps of body against role_assignment_policy.ps1
// and list.ps1 with the fake cmdlets.
func runPolicyScripts(t *testing.T, body string) string {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not installed")
	}
	dir := t.TempDir()
	for _, name := range []string{"role_assignment_policy.ps1", "list.ps1", "common.ps1"} {
		data, err := os.ReadFile(filepath.Join("scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{"auth.ps1": policyAuth, "driver.ps1": roleDriver + body} {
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

// Destroying the default role assignment policy must fail before any of its
// assignments is removed (the policy would be left without roles): the
// built-in one, and a custom one somebody made the default outside Terraform.
func TestPolicyDeleteRefusesDefaultBeforeAnyRemoval(t *testing.T) {
	out := runPolicyScripts(t, `
Step "builtin" role_assignment_policy.ps1 Delete "Default Role Assignment Policy" $null
Step "custom" role_assignment_policy.ps1 Delete "Lyon Users" $null
"assignments left: " + $global:Assignments.Count
`)
	expectLines(t, out,
		"RoleAssignmentPolicy Delete failed: Default Role Assignment Policy is the default role assignment policy: "+
			"make another policy the default first, or stop managing it with a removed block (destroy = false).",
		"builtin calls: \n",
		"RoleAssignmentPolicy Delete failed: Lyon Users is the default role assignment policy:",
		"custom calls: \n",
		"assignments left: 5",
	)
}

// A policy that is not the default is emptied, then removed: Exchange refuses
// the removal of a policy that still has assignments. A policy that is gone is
// not an error.
func TestPolicyDeleteRemovesAssignmentsThenPolicy(t *testing.T) {
	out := runPolicyScripts(t, `
Step "delete" role_assignment_policy.ps1 Delete "Paris Users" $null
Step "gone" role_assignment_policy.ps1 Delete "Nope" $null
`)
	expectLines(t, out,
		"delete: {}",
		"delete calls: RemoveAssignment MyBaseOptions-Paris Users; RemoveAssignment MyContactInformation-Paris Users; RemovePolicy Paris Users\n",
		"gone: {}", "gone calls: \n",
	)
}

// Exchange refuses to remove a policy that mailboxes still use, after the
// script took its roles away: the roles are given back, so the users of the
// policy keep their end-user rights, and Exchange's message is the error. A
// restore that fails too puts both messages in the error.
func TestPolicyDeleteRestoresRolesOnFailure(t *testing.T) {
	out := runPolicyScripts(t, `
$global:FailRemovePolicy = $true
Step "restore" role_assignment_policy.ps1 Delete "Paris Users" $null
"assignments: " + (@($global:Assignments.Keys | Where-Object { $_ -like "*-Paris Users" } | Sort-Object) -join ",")
$global:FailNewAssignment = "MyContactInformation"
Step "both" role_assignment_policy.ps1 Delete "Paris Users" $null
`)
	expectLines(t, out,
		"RoleAssignmentPolicy Delete failed: The role assignment policy Paris Users can't be removed because it is assigned to mailboxes.",
		"restore calls: RemoveAssignment MyBaseOptions-Paris Users; RemoveAssignment MyContactInformation-Paris Users; "+
			"NewAssignment Policy=Paris Users Role=MyBaseOptions; NewAssignment Policy=Paris Users Role=MyContactInformation\n",
		"assignments: MyBaseOptions-Paris Users,MyContactInformation-Paris Users",
		"New-ManagementRoleAssignment failed for MyContactInformation.",
	)
}

// The removal of an assignment can fail too, before the policy itself is
// removed: the roles removed so far are given back, the policy is not removed,
// and the error holds Exchange's message.
func TestPolicyDeleteRestoresRolesWhenAssignmentRemovalFails(t *testing.T) {
	out := runPolicyScripts(t, `
$global:FailRemoveAssignment = "MyContactInformation-Paris Users"
Step "restore" role_assignment_policy.ps1 Delete "Paris Users" $null
"assignments: " + (@($global:Assignments.Keys | Where-Object { $_ -like "*-Paris Users" } | Sort-Object) -join ",")
"policy left: " + $global:Policies.Contains("Paris Users")
`)
	expectLines(t, out,
		"RoleAssignmentPolicy Delete failed: Remove-ManagementRoleAssignment failed for MyContactInformation-Paris Users.",
		"restore calls: RemoveAssignment MyBaseOptions-Paris Users; NewAssignment Policy=Paris Users Role=MyBaseOptions\n",
		"assignments: MyBaseOptions-Paris Users,MyContactInformation-Paris Users",
		"policy left: True",
	)
}

// An assignment can be gone although its removal failed: Exchange did it, then
// timed out, and the retry answers "not found". It counts as removed, so its
// role is given back when the destroy fails later. "Not found" on the first
// call stays an error, sent only once. When the last attempt times out too, the
// script reads again: an assignment that is gone counts as removed; when it is
// still there, or the read fails, the error is the one of the removal.
func TestPolicyDeleteCountsRetriedRemovals(t *testing.T) {
	out := runPolicyScripts(t, `
function Run($Label) {
    Step $Label role_assignment_policy.ps1 Delete "Paris Users" $null
    "$Label timeouts: $global:Timeouts"
    "$Label tries: $global:Tries"
}
$b = "MyBaseOptions-Paris Users"
$c = "MyContactInformation-Paris Users"
Reset-Stub
$global:FailRemovePolicy = $true
$global:TimeoutAssignment = $b
$global:TimeoutAfterRemoval = $true
Run "retried"
Reset-Stub
$global:TimeoutAssignment = $b
Run "retriedok"
Reset-Stub
$global:MissingAssignment = $c
Run "missing"
# Every attempt on the last assignment times out.
function Set-LastTimeout([bool]$AfterRemoval) {
    Reset-Stub
    $global:TimeoutAssignment = $c
    $global:TimeoutEvery = $true
    $global:TimeoutAfterRemoval = $AfterRemoval
}
Set-LastTimeout $true
$global:FailRemovePolicy = $true
Run "lastgone"
Set-LastTimeout $true
Run "lastgoneok"
Set-LastTimeout $false
Run "laststill"
Set-LastTimeout $true
$global:FailReadAfterTimeout = "Get-ManagementRoleAssignment failed."
Run "lastreadfail"
`)
	const (
		removeB = "RemoveAssignment MyBaseOptions-Paris Users"
		removeC = "RemoveAssignment MyContactInformation-Paris Users"
		newB    = "NewAssignment Policy=Paris Users Role=MyBaseOptions"
		newC    = "NewAssignment Policy=Paris Users Role=MyContactInformation"
		mailbox = "RoleAssignmentPolicy Delete failed: The role assignment policy Paris Users can't be removed " +
			"because it is assigned to mailboxes."
	)
	expectLines(t, out,
		"retried calls: "+removeB+"; "+removeC+"; "+newB+"; "+newC+"\n",
		"retried timeouts: 1\n", "retried tries: 2\n",
		"retriedok: {}",
		"retriedok calls: "+removeB+"; "+removeC+"; RemovePolicy Paris Users\n",
		"retriedok timeouts: 1\n", "retriedok tries: 2\n",
		"missing calls: "+removeB+"; "+newB+"\n",
		"missing tries: 1\n",
		"RoleAssignmentPolicy Delete failed: The operation couldn't be performed because object "+
			"'MyContactInformation-Paris Users' couldn't be found on 'DC01.contoso.com'.",
		"lastgone calls: "+removeB+"; "+removeC+"; "+newB+"; "+newC+"\n",
		"lastgone timeouts: 4\n",
		"lastgoneok: {}",
		"lastgoneok calls: "+removeB+"; "+removeC+"; RemovePolicy Paris Users\n",
		"lastgoneok timeouts: 4\n",
		"laststill calls: "+removeB+"; "+newB+"\n",
		"laststill timeouts: 4\n",
		"lastreadfail calls: "+removeB+"; "+removeC+"; "+newB+"\n",
		"lastreadfail timeouts: 4\n",
	)
	// retried and lastgone: the policy removal is the error.
	if n := strings.Count(out, mailbox); n != 2 {
		t.Errorf("mailbox message %d times, want 2, in:\n%s", n, out)
	}
	// laststill and lastreadfail: the removal of the assignment is the error.
	timedOut := "RoleAssignmentPolicy Delete failed: The operation has timed out."
	if n := strings.Count(out, timedOut); n != 2 {
		t.Errorf("timeout message %d times, want 2, in:\n%s", n, out)
	}
	if strings.Contains(out, "Get-ManagementRoleAssignment failed.") {
		t.Errorf("the error of the second read is shown, in:\n%s", out)
	}
}

// An update that takes a role away counts a removal the way destroy does:
// "not found" after a retry means an earlier attempt did it, and when every
// attempt times out the script reads again. "Not found" on the first call, or
// an assignment still there, stays the error of the update.
func TestPolicyUpdateCountsRetriedRemovals(t *testing.T) {
	out := runPolicyScripts(t, `
function Run($Label) {
    Step $Label role_assignment_policy.ps1 Update "Paris Users" @{ Roles = @("MyContactInformation") }
    "$Label timeouts: $global:Timeouts"
    "$Label tries: $global:Tries"
}
$b = "MyBaseOptions-Paris Users"
Reset-Stub
$global:TimeoutAssignment = $b
$global:TimeoutAfterRemoval = $true
Run "retried"
Reset-Stub
$global:TimeoutAssignment = $b
$global:TimeoutAfterRemoval = $true
$global:TimeoutEvery = $true
Run "lastgone"
Reset-Stub
$global:TimeoutAssignment = $b
$global:TimeoutEvery = $true
Run "laststill"
Reset-Stub
$global:MissingAssignment = $b
Run "missing"
`)
	const (
		removeB = "RemoveAssignment MyBaseOptions-Paris Users"
		updated = `"Roles":["MyContactInformation"]`
	)
	expectLines(t, out,
		"retried calls: "+removeB+"\n",
		"retried timeouts: 1\n", "retried tries: 2\n",
		"lastgone calls: "+removeB+"\n",
		"lastgone timeouts: 4\n",
		"laststill calls: \n",
		"laststill timeouts: 4\n",
		"RoleAssignmentPolicy Update failed: The operation has timed out.",
		"missing calls: \n",
		"missing tries: 1\n",
		"RoleAssignmentPolicy Update failed: The operation couldn't be performed because object "+
			"'MyBaseOptions-Paris Users' couldn't be found on 'DC01.contoso.com'.",
	)
	// retried and lastgone end well, with the role gone.
	if n := strings.Count(out, updated); n != 2 {
		t.Errorf("updated policy %d times, want 2, in:\n%s", n, out)
	}
}

// Exchange may write a role as "\<role>": the script gives the role name, the
// way the configuration has it, and a role already there is not added again.
func TestPolicyRolesLeafNames(t *testing.T) {
	out := runPolicyScripts(t, `
Step "get" role_assignment_policy.ps1 Get "Paris Users" $null
Step "same" role_assignment_policy.ps1 Update "Paris Users" @{ Roles = @("MyContactInformation", "mybaseoptions"); Description = "stub" }
Step "missing" role_assignment_policy.ps1 Get "Nope" $null
`)
	expectLines(t, out,
		`"Roles":["MyBaseOptions","MyContactInformation"]`,
		"same calls: \n",
		"missing: \n",
	)
}

// The script creates the policy with its roles and its description, and on
// update adds the roles that are missing, removes the assignments of the
// roles that are left out, and writes the description only when it differs.
// The built-in policy can be read, never changed.
func TestPolicyScript(t *testing.T) {
	out := runPolicyScripts(t, `
Step "create" role_assignment_policy.ps1 Create "TF-CI-Policy" @{ Roles = @("MyBaseOptions", "MyName"); Description = "test" }
Step "update" role_assignment_policy.ps1 Update "TF-CI-Policy" @{ Roles = @("MyBaseOptions", "MyContactInformation"); Description = "changed" }
Step "builtin" role_assignment_policy.ps1 Update "Default Role Assignment Policy" @{ Roles = @("MyBaseOptions"); Description = "x" }
Step "builtin-get" role_assignment_policy.ps1 Get "Default Role Assignment Policy" $null
`)
	expectLines(t, out,
		"create calls: NewPolicy Description=test Name=TF-CI-Policy Roles=MyBaseOptions,MyName\n",
		`"Name":"TF-CI-Policy","Description":"test","IsDefault":false,"Roles":["MyBaseOptions","MyName"]`,
		"update calls: SetPolicy Description=changed; NewAssignment Policy=TF-CI-Policy Role=MyContactInformation; RemoveAssignment MyName-TF-CI-Policy\n",
		"RoleAssignmentPolicy Update failed: Default Role Assignment Policy is a built-in role assignment policy: it can be read, not changed.",
		"builtin calls: \n",
		`"IsDefault":true`,
	)
}

// terraform query lists the custom policies: the built-in one is read with
// the data source.
func TestListSkipsBuiltInPolicies(t *testing.T) {
	out := runPolicyScripts(t, `
"list: " + (& "$PSScriptRoot/list.ps1" -Noun RoleAssignmentPolicy -Property Name 2>&1)
`)
	expectLines(t, out, `list: ["Paris Users","Lyon Users"]`)
}
