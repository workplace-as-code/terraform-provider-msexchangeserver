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
