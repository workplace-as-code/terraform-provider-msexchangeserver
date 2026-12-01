// Package tools holds helper scripts for administrators. The tests keep them
// consistent with the bridge scripts embedded in the provider.
package tools

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const roleGroupScript = "new_role_group.ps1"

var (
	cmdletRe   = regexp.MustCompile(`\b(?:Add|Get|Set|New|Remove|Enable|Disable|Import|Update)-[A-Z][A-Za-z]+`)
	functionRe = regexp.MustCompile(`(?m)^\s*function\s+([A-Za-z]+-[A-Za-z]+)`)
	listRe     = regexp.MustCompile(`(?s)\$ProviderCmdlets = @\((.*?)\n\)`)
	// rbacListRe matches the cmdlets of the Exchange RBAC resources, which the
	// role group only gets with -IncludeRoleManagement.
	rbacListRe = regexp.MustCompile(`(?s)\$RoleManagementCmdlets = @\((.*?)\n\)`)
	rolesRe    = regexp.MustCompile(`(?s)\$ProviderRoles = @\((.*?)\n\)`)
	// customRoleRe matches one entry of $CustomRoles: name, parent, cmdlets.
	customRoleRe = regexp.MustCompile(`(?s)@\{ Name = "([^"]+)"; Parent = "([^"]+)"; Cmdlets = @\((.*?)\) \}`)
	// guideRoleRe matches the role list of the authentication guide: one
	// "- **Role**" item per role, alone on its line.
	guideRoleRe = regexp.MustCompile(`(?m)^- \*\*([^*]+)\*\*$`)
	quotedRe    = regexp.MustCompile(`"([^"]+)"`)
	// customRolesRe and readCustomRolesRe match the two tables of custom roles.
	customRolesRe     = regexp.MustCompile(`(?s)\n\$CustomRoles = @\((.*?)\n\)\n`)
	readCustomRolesRe = regexp.MustCompile(`(?s)\n\$ReadCustomRoles = @\((.*?)\n\)\n`)
)

var (
	specNounRe      = regexp.MustCompile(`noun:\s*"([A-Za-z]+)"`)
	specSingletonRe = regexp.MustCompile(`singleton:\s*true`)
	specAdoptedRe   = regexp.MustCompile(`adopted:\s*true`)
	// Edge-only specs: Edge has no RBAC, so their cmdlets are not in the role group.
	specEdgeOnlyRe = regexp.MustCompile(`edgeOnly:\s*true`)
	// ipListEntrySpec(typeName, noun, ...) builds an Edge-only spec.
	specIPListEntryRe = regexp.MustCompile(`ipListEntrySpec\("[a-z_]+", "([A-Za-z]+)"`)
	// virtualDirectorySpec(typeName, noun, ...) builds an adopted spec.
	specVirtualDirRe = regexp.MustCompile(`virtualDirectorySpec\("[a-z_]+", "([A-Za-z]+)"`)
)

// specCmdlets returns the cmdlets the generic resources (internal/resources/specs.go)
// call through object.ps1, which builds the names from the noun.
func specCmdlets(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("../internal/resources/specs.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, block := range specBlocks(data) {
		m := specNounRe.FindStringSubmatch(block)
		if m == nil || specEdgeOnlyRe.MatchString(block) {
			continue
		}
		verbs := []string{"Get", "New", "Set", "Remove"}
		if specSingletonRe.MatchString(block) || specAdoptedRe.MatchString(block) {
			verbs = []string{"Get", "Set"}
		}
		for _, v := range verbs {
			out = append(out, v+"-"+m[1])
		}
	}
	for _, m := range specVirtualDirRe.FindAllStringSubmatch(string(data), -1) {
		out = append(out, "Get-"+m[1], "Set-"+m[1])
	}
	if len(out) == 0 {
		t.Fatal("no noun found in specs.go")
	}
	return out
}

// specBlocks splits specs.go into the text of each spec literal of
// objectSpecs, from its opening brace to its closing one.
func specBlocks(data []byte) []string {
	var out []string
	for _, block := range strings.Split(string(data), "\n\t{\n")[1:] {
		if end := strings.Index(block, "\n\t},\n"); end >= 0 {
			block = block[:end]
		}
		out = append(out, block)
	}
	return out
}

// edgeOnlyNouns returns the nouns of the Edge-only specs, whose cmdlets the
// bridge scripts run without a management role.
func edgeOnlyNouns(t *testing.T) map[string]bool {
	t.Helper()
	data, err := os.ReadFile("../internal/resources/specs.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, block := range specBlocks(data) {
		if m := specNounRe.FindStringSubmatch(block); m != nil && specEdgeOnlyRe.MatchString(block) {
			out[m[1]] = true
		}
	}
	for _, m := range specIPListEntryRe.FindAllStringSubmatch(string(data), -1) {
		out[m[1]] = true
	}
	return out
}

// builtins are PowerShell helpers used by the bridge scripts, not Exchange
// cmdlets, so they need no management role. Set-CASMailbox,
// Set-ExternalInOutlook, Update-AddressList, Update-GlobalAddressList and
// Update-OfflineAddressBook only appear in comments.
var builtins = map[string]bool{
	"Get-Command": true, "Get-Item": true, "Import-Module": true, "Import-PSSession": true, "Get-PSSession": true, "Get-PSSnapin": true, "Get-TypeData": true,
	"New-Object": true, "New-PSSession": true, "New-PSSessionOption": true, "Remove-PSSession": true,
	"Remove-TypeData": true, "Set-StrictMode": true, "Set-CASMailbox": true, "Set-ExternalInOutlook": true,
	"Add-PSSnapin": true, "Add-Type": true,
	"Update-AddressList": true, "Update-GlobalAddressList": true, "Update-OfflineAddressBook": true,
}

// bridgeScripts returns the content of the bridge scripts and the names of the
// helper functions they define.
func bridgeScripts(t *testing.T) (scripts []string, helpers map[string]bool) {
	t.Helper()
	files, err := filepath.Glob("../bridge/scripts/*.ps1")
	if err != nil || len(files) == 0 {
		t.Fatalf("no bridge scripts found: %v", err)
	}
	helpers = map[string]bool{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		scripts = append(scripts, string(data))
		for _, m := range functionRe.FindAllStringSubmatch(string(data), -1) {
			helpers[m[1]] = true
		}
	}
	return scripts, helpers
}

// verbNounRe matches any Verb-Noun token, whatever the verb.
var verbNounRe = regexp.MustCompile(`\b[A-Z][A-Za-z]+-[A-Z][A-Za-z]+`)

// powerShellCommands are the Verb-Noun tokens of the bridge scripts whose verb
// cmdletRe does not know and that are not Exchange cmdlets. View-Only comes
// from a comment.
var powerShellCommands = map[string]bool{
	"ConvertFrom-Json": true, "ConvertTo-Json": true, "ConvertTo-SecureString": true,
	"ForEach-Object": true, "Invoke-Command": true, "Join-Path": true, "Out-Null": true,
	"Select-Object": true, "Sort-Object": true, "Start-Sleep": true, "Test-Path": true,
	"Where-Object": true, "Write-Error": true, "Write-Output": true, "View-Only": true,
}

// bridgeCmdlets only finds the verbs of cmdletRe: a cmdlet with another verb
// would be missing from test/cmdlets.txt, and never checked by the preflight.
func TestBridgeCmdletVerbsAreKnown(t *testing.T) {
	scripts, helpers := bridgeScripts(t)
	unknown := map[string]bool{}
	for _, s := range scripts {
		for _, c := range verbNounRe.FindAllString(s, -1) {
			if cmdletRe.FindString(c) != c && !helpers[c] && !powerShellCommands[c] {
				unknown[c] = true
			}
		}
	}
	for c := range unknown {
		t.Errorf("%s: add its verb to cmdletRe if it is an Exchange cmdlet, "+
			"else add it to powerShellCommands", c)
	}
}

func bridgeCmdlets(t *testing.T) []string {
	t.Helper()
	scripts, helpers := bridgeScripts(t)
	found := map[string]bool{}
	for _, s := range scripts {
		for _, c := range cmdletRe.FindAllString(s, -1) {
			found[c] = true
		}
	}
	for _, c := range specCmdlets(t) {
		found[c] = true
	}
	edgeOnly := edgeOnlyNouns(t)
	var out []string
	for c := range found {
		if !builtins[c] && !helpers[c] && !edgeOnly[c[strings.Index(c, "-")+1:]] {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// quotedList returns the quoted items of the PowerShell list that re matches
// in the role group script.
func quotedList(t *testing.T, re *regexp.Regexp, name string) []string {
	t.Helper()
	data, err := os.ReadFile(roleGroupScript)
	if err != nil {
		t.Fatal(err)
	}
	block := re.FindStringSubmatch(string(data))
	if block == nil {
		t.Fatalf("%s list not found", name)
	}
	var out []string
	for _, m := range quotedRe.FindAllStringSubmatch(block[1], -1) {
		out = append(out, m[1])
	}
	return out
}

// Every cmdlet the bridge runs is in $ProviderCmdlets, or in
// $RoleManagementCmdlets when it belongs to the Exchange RBAC resources. The
// second list may hold cmdlets the bridge does not run yet: the rights of a
// release are granted before its resources are written.
func TestRoleGroupScriptListsEveryBridgeCmdlet(t *testing.T) {
	rbac := map[string]bool{}
	for _, c := range quotedList(t, rbacListRe, "$RoleManagementCmdlets") {
		rbac[c] = true
	}
	listed := quotedList(t, listRe, "$ProviderCmdlets")
	sort.Strings(listed)
	var want []string
	for _, c := range bridgeCmdlets(t) {
		if !rbac[c] {
			want = append(want, c)
		}
	}
	if strings.Join(listed, ",") != strings.Join(want, ",") {
		t.Errorf("$ProviderCmdlets in %s is out of date.\nlisted: %v\nbridge (without $RoleManagementCmdlets): %v", roleGroupScript, listed, want)
	}
}

// The RBAC cmdlets belong to $RoleManagementCmdlets, never to $ProviderCmdlets:
// they are only checked and granted with -IncludeRoleManagement.
func TestRoleManagementCmdletsAreSeparate(t *testing.T) {
	rbac := map[string]bool{}
	for _, c := range quotedList(t, rbacListRe, "$RoleManagementCmdlets") {
		rbac[c] = true
	}
	if len(rbac) == 0 {
		t.Fatal("$RoleManagementCmdlets is empty")
	}
	for _, c := range quotedList(t, listRe, "$ProviderCmdlets") {
		if rbac[c] {
			t.Errorf("%s is in $ProviderCmdlets and in $RoleManagementCmdlets", c)
		}
	}
}

func TestFindUncoveredCmdlets(t *testing.T) {
	if _, err := exec.LookPath("pwsh"); err != nil {
		t.Skip("pwsh not installed")
	}
	script := `
$env:MSEXCHANGESERVER_ROLEGROUP_NO_RUN = "1"
. ./` + roleGroupScript + `
$byCmdlet = @{
  "Get-TransportRule" = @("Transport Rules", "Organization Management")
  "Get-Mailbox"       = @("Mail Recipient Creation", "Retention Management")
  "New-Mailbox"       = @("Mail Recipient Creation")
}
$missing = Find-UncoveredCmdlets -RolesByCmdlet $byCmdlet -Roles @("Transport Rules", "Retention Management")
$none = Find-UncoveredCmdlets -RolesByCmdlet $byCmdlet -Roles @("Transport Rules", "Mail Recipient Creation")
@{ missing = @($missing); none = @($none) } | ConvertTo-Json -Compress
`
	out, err := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		t.Fatalf("pwsh: %v\n%s", err, out)
	}
	var res struct {
		Missing []string `json:"missing"`
		None    []string `json:"none"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if strings.Join(res.Missing, ",") != "New-Mailbox" || len(res.None) != 0 {
		t.Errorf("got %+v, want only New-Mailbox uncovered, then nothing", res)
	}
}

func TestCustomRoleNames(t *testing.T) {
	if _, err := exec.LookPath("pwsh"); err != nil {
		t.Skip("pwsh not installed")
	}
	run := func(args string) (string, error) {
		script := `
$env:MSEXCHANGESERVER_ROLEGROUP_NO_RUN = "1"
. ./` + roleGroupScript + ` ` + args + `
((@($CustomRoles) + @($ReadCustomRoles)) | ForEach-Object { "$($_.Name)=$($_.Role)" }) -join "|"
"group=$ReadRoleGroupName"
`
		out, err := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	out, err := run(`-RoleGroupName RG-TF`)
	if err != nil || !strings.Contains(out, "Certificates=RG-TF Certificates") {
		t.Errorf("default names: %v %s", err, out)
	}
	out, err = run(`-CustomRolePrefix CR-TF- -CustomRoleNames @{ Certificates = "CR-CERT" }`)
	if err != nil || !strings.Contains(out, "Certificates=CR-CERT") || !strings.Contains(out, "Databases=CR-TF-Databases") {
		t.Errorf("prefix and names: %v %s", err, out)
	}
	out, err = run(`-RoleGroupName RG-TF -CustomRolePrefix CR-TF- -CustomRoleNames @{ Read = "CR-READ" }`)
	if err != nil || !strings.Contains(out, "Read=CR-READ") || !strings.Contains(out, "group=RG-TF-read") {
		t.Errorf("read role and group names: %v %s", err, out)
	}
	if out, err = run(`-ReadRoleGroupName RG-TF-RO`); err != nil || !strings.Contains(out, "group=RG-TF-RO") {
		t.Errorf("-ReadRoleGroupName: %v %s", err, out)
	}
	// -RemoveExtraRoles would strip the roles of these groups.
	for _, args := range []string{`-ReadRoleGroupName "View-Only Organization Management"`,
		`-RoleGroupName RG-TF -ReadRoleGroupName rg-tf`} {
		if out, err = run(args); err == nil {
			t.Errorf("%s must fail: %s", args, out)
		}
	}
	if out, err = run(`-CustomRoleNames @{ Certificate = "CR-CERT" }`); err == nil {
		t.Errorf("an unknown custom role name must fail: %s", out)
	}
	if out, err = run(`-CustomRoleNames @{ Certificates = "CR-X"; Databases = "CR-X" }`); err == nil {
		t.Errorf("two custom roles with the same name must fail: %s", out)
	}
}

// TestGuideListsTheProviderRoles keeps the role list of the authentication
// guide in line with $ProviderRoles, so that the docs say exactly what the
// role group grants.
func TestGuideListsTheProviderRoles(t *testing.T) {
	roles := quotedList(t, rolesRe, "$ProviderRoles")
	guide, err := os.ReadFile(filepath.Join("..", "templates", "guides", "authentication.md"))
	if err != nil {
		t.Fatal(err)
	}
	var documented []string
	for _, m := range guideRoleRe.FindAllStringSubmatch(string(guide), -1) {
		documented = append(documented, m[1])
	}
	if strings.Join(documented, ",") != strings.Join(roles, ",") {
		t.Errorf("the authentication guide lists %v, the script grants %v", documented, roles)
	}
	// The Exchange RBAC resources need Role Management (a switch of the
	// script, so not in $ProviderRoles) and a delegating assignment of each
	// role the account hands out.
	for _, want := range []string{"Role Management", "delegating assignment"} {
		if !strings.Contains(string(guide), want) {
			t.Errorf("the authentication guide does not mention %q", want)
		}
	}
}

// TestCustomRolesKeepTheBridgeCmdlets checks each custom role of $CustomRoles:
// for every noun of its list that the bridge runs, the role keeps exactly the
// cmdlets the bridge runs on that noun. A new cmdlet in a script cannot be
// forgotten, and the role never keeps more than needed. Nouns the bridge does
// not run yet are skipped: the roles of a release are granted before its
// resources are written.
func TestCustomRolesKeepTheBridgeCmdlets(t *testing.T) {
	script, err := os.ReadFile(roleGroupScript)
	if err != nil {
		t.Fatal(err)
	}
	block := customRolesRe.FindStringSubmatch(string(script))
	if block == nil {
		t.Fatal("$CustomRoles not found")
	}
	roles := customRoleRe.FindAllStringSubmatch(block[1], -1)
	if len(roles) == 0 {
		t.Fatal("$CustomRoles entries not found")
	}
	bridgeByNoun := map[string][]string{}
	for _, c := range bridgeCmdlets(t) {
		noun := c[strings.Index(c, "-")+1:]
		bridgeByNoun[noun] = append(bridgeByNoun[noun], c)
	}
	// Together, the custom roles keep every cmdlet the bridge runs on a noun
	// they hold: a role may keep part of them when its parent built-in role
	// has only those (Exchange Servers has Set-MapiVirtualDirectory, for
	// -IISAuthenticationMethods, but not Get-MapiVirtualDirectory).
	keptByNoun := map[string]map[string]bool{}
	for _, role := range roles {
		for _, m := range quotedRe.FindAllStringSubmatch(role[3], -1) {
			noun := m[1][strings.Index(m[1], "-")+1:]
			if keptByNoun[noun] == nil {
				keptByNoun[noun] = map[string]bool{}
			}
			keptByNoun[noun][m[1]] = true
		}
	}
	for noun, keptSet := range keptByNoun {
		want, ok := bridgeByNoun[noun]
		if !ok {
			continue
		}
		var kept []string
		for c := range keptSet {
			kept = append(kept, c)
		}
		sort.Strings(kept)
		if strings.Join(kept, ",") != strings.Join(want, ",") {
			t.Errorf("the custom roles keep %v, the bridge runs %v", kept, want)
		}
	}
}

// Set-MapiVirtualDirectory -IISAuthenticationMethods comes with the built-in
// Exchange Servers role, not Exchange Virtual Directories: the custom role
// derived from Exchange Servers must hold the MAPI cmdlets too (RBAC adds up
// the parameters a cmdlet gets from each role).
func TestMapiAuthenticationFromExchangeServers(t *testing.T) {
	script, err := os.ReadFile(roleGroupScript)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range customRoleRe.FindAllStringSubmatch(string(script), -1) {
		if role[1] != "Client Access" {
			continue
		}
		// Outlook Anywhere too: in Exchange Virtual Directories, Get-OutlookAnywhere
		// only has -ShowMailboxVirtualDirectories (no -Identity, no -Server).
		for _, c := range []string{"Set-MapiVirtualDirectory", "Get-OutlookAnywhere", "Set-OutlookAnywhere"} {
			if !strings.Contains(role[3], `"`+c+`"`) {
				t.Errorf("custom role Client Access lacks %s: %s", c, role[3])
			}
		}
		return
	}
	t.Fatal("custom role Client Access not found")
}

// TestCmdletListFile keeps test/cmdlets.txt, the cmdlets test/run.ps1 checks
// before the integration tests, equal to the cmdlets the bridge runs. The lab
// copies only the test folder to the Windows machine that runs the tests.
// UPDATE_CMDLETS=1 rewrites the file.
func TestCmdletListFile(t *testing.T) {
	const file = "../test/cmdlets.txt"
	const updateEnv = "UPDATE_CMDLETS"
	want := strings.Join(bridgeCmdlets(t), "\n") + "\n"
	// Read before updating: go test only reruns a cached test when a file it
	// read or a variable it looked up changes.
	data, err := os.ReadFile(file)
	if os.Getenv(updateEnv) != "" {
		if err := os.WriteFile(file, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err != nil || string(data) != want {
		t.Errorf("%s is out of date (%v): run %s=1 go test ./tools -run TestCmdletListFile", file, err, updateEnv)
	}
}

// The built-in POP3 And IMAP4 Protocols role also has Set-ExchangeFeature,
// which approves or blocks the features flighted to every server: the role
// group gets a custom role that keeps only the POP3 and IMAP4 cmdlets.
func TestPopImapThroughACustomRole(t *testing.T) {
	if roles := quotedList(t, rolesRe, "$ProviderRoles"); strings.Contains(strings.Join(roles, ","), "POP3 And IMAP4 Protocols") {
		t.Errorf("$ProviderRoles grants the built-in POP3 And IMAP4 Protocols role: %v", roles)
	}
	script, err := os.ReadFile(roleGroupScript)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range customRoleRe.FindAllStringSubmatch(string(script), -1) {
		if role[2] != "POP3 And IMAP4 Protocols" {
			continue
		}
		var kept []string
		for _, m := range quotedRe.FindAllStringSubmatch(role[3], -1) {
			kept = append(kept, m[1])
		}
		if got := strings.Join(kept, ","); got != "Get-ImapSettings,Get-PopSettings,Set-ImapSettings,Set-PopSettings" {
			t.Errorf("custom role %s keeps %s", role[1], got)
		}
		return
	}
	t.Fatal("no custom role from POP3 And IMAP4 Protocols")
}

// The read role group holds the Get- cmdlets that View-Only Organization
// Management lacks, and nothing else: Get-AuthenticationPolicy is only in
// Organization Configuration.
func TestReadCustomRolesKeepOnlyGetCmdlets(t *testing.T) {
	script, err := os.ReadFile(roleGroupScript)
	if err != nil {
		t.Fatal(err)
	}
	block := readCustomRolesRe.FindStringSubmatch(string(script))
	if block == nil {
		t.Fatal("$ReadCustomRoles not found")
	}
	found := false
	for _, role := range customRoleRe.FindAllStringSubmatch(block[1], -1) {
		for _, m := range quotedRe.FindAllStringSubmatch(role[3], -1) {
			if !strings.HasPrefix(m[1], "Get-") {
				t.Errorf("read custom role %s keeps %s", role[1], m[1])
			}
			if m[1] == "Get-AuthenticationPolicy" && role[2] == "Organization Configuration" {
				found = true
			}
		}
	}
	if !found {
		t.Error("no read custom role keeps Get-AuthenticationPolicy from Organization Configuration")
	}
}

// The authentication guide documents the read role group and its roles.
func TestGuideListsTheReadRoleGroup(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "templates", "guides", "authentication.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"terraform-msexchangeserver-read", "-ReadRoleGroupName", "`terraform-msexchangeserver Read`"} {
		if !strings.Contains(string(guide), want) {
			t.Errorf("the authentication guide does not mention %s", want)
		}
	}
}

// TestIncludeRoleManagement checks that Role Management and its cmdlets are
// only part of the role group with -IncludeRoleManagement: without the switch
// the script grants and checks exactly what it did before the RBAC resources.
func TestIncludeRoleManagement(t *testing.T) {
	if _, err := exec.LookPath("pwsh"); err != nil {
		t.Skip("pwsh not installed")
	}
	run := func(args string) string {
		script := `
$env:MSEXCHANGESERVER_ROLEGROUP_NO_RUN = "1"
. ./` + roleGroupScript + ` ` + args + `
"$($ProviderRoles -contains 'Role Management') $($ProviderCmdlets -contains 'New-RoleGroup')"
`
		out, err := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
		if err != nil {
			t.Fatalf("pwsh: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if out := run(""); out != "False False" {
		t.Errorf("without the switch: %s, want False False", out)
	}
	if out := run("-IncludeRoleManagement"); out != "True True" {
		t.Errorf("with -IncludeRoleManagement: %s, want True True", out)
	}
}

// TestDelegatingRoles: the roles the write group may hand out get a delegating
// assignment, only with -IncludeRoleManagement (Exchange requires it to derive
// or assign a role).
func TestDelegatingRoles(t *testing.T) {
	if _, err := exec.LookPath("pwsh"); err != nil {
		t.Skip("pwsh not installed")
	}
	run := func(args string) (string, error) {
		script := `
$env:MSEXCHANGESERVER_ROLEGROUP_NO_RUN = "1"
. ./` + roleGroupScript + ` ` + args + `
$DelegatingRoles -join "|"
`
		out, err := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if out, err := run(`-DelegatingRoles "Mail Recipients"`); err == nil {
		t.Errorf("-DelegatingRoles without -IncludeRoleManagement must fail: %s", out)
	}
	out, err := run(`-IncludeRoleManagement -DelegatingRoles "Mail Recipients","MyBaseOptions"`)
	if err != nil || out != "Mail Recipients|MyBaseOptions" {
		t.Errorf("with -IncludeRoleManagement: %v %s", err, out)
	}
}
