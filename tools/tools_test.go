// Package tools holds helper scripts for administrators. The tests keep them
// consistent with the bridge scripts embedded in the provider.
package tools

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

const roleGroupScript = "new_role_group.ps1"

var (
	cmdletRe   = regexp.MustCompile(`\b(?:Add|Get|Set|New|Remove|Enable|Disable|Import|Update)-[A-Z][A-Za-z]+`)
	functionRe = regexp.MustCompile(`(?m)^\s*function\s+([A-Za-z]+-[A-Za-z]+)`)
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

const (
	guideFile    = "../templates/guides/authentication.md"
	guideSection = "### Roles and cmdlets"
	// roleManagementRole holds the cmdlets of the Exchange RBAC resources.
	roleManagementRole = "Role Management"
)

var (
	// guideTokenRe matches a cmdlet in the Cmdlets cell of a row of the guide: a
	// full Verb-Noun, or *-Noun for every verb the provider runs on that noun.
	guideTokenRe = regexp.MustCompile("`((?:\\*|[A-Za-z]+)-[A-Za-z]+)`")
	// guideNextHeadingRe ends the section of the guide.
	guideNextHeadingRe = regexp.MustCompile(`(?m)^#{1,3} `)
)

// roleManagementNouns are the nouns of the Exchange RBAC resources.
var roleManagementNouns = map[string]bool{
	"ManagementRole": true, "ManagementRoleAssignment": true, "ManagementRoleEntry": true,
	"ManagementScope": true, "RoleGroup": true, "RoleAssignmentPolicy": true,
}

// guideOverlapAllowed lists the cmdlets that both a built-in role and a custom
// role of the guide may hold.
var guideOverlapAllowed = map[string]bool{}

// splitCmdlets are the cmdlets that custom roles must keep from given built-in
// roles: Exchange adds up the parameters a cmdlet gets from each role, so the
// cmdlets of a noun are not enough. -IISAuthenticationMethods comes with
// Exchange Servers, and in Exchange Virtual Directories Get-OutlookAnywhere has
// no -Identity nor -Server.
var splitCmdlets = map[string][]string{
	"Set-MapiVirtualDirectory": {"Exchange Servers", "Exchange Virtual Directories"},
	"Get-OutlookAnywhere":      {"Exchange Servers"},
	"Set-OutlookAnywhere":      {"Exchange Servers"},
}

// The three kinds of tables of the section, told apart by their header.
const (
	builtinTable = "built-in roles" // | Role | Cmdlets |
	customTable  = "custom roles"   // | Custom role | From | Cmdlets | The built-in role can also |
	readTable    = "read roles"     // | Custom role | From | Cmdlets |
)

// guideRow is one row of a table of the "Roles and cmdlets" section.
type guideRow struct {
	table  string
	name   string   // first cell, without markup
	from   string   // parent of a custom role
	tokens []string // cmdlets of the Cmdlets cell
}

// guideRows reads the tables of the "Roles and cmdlets" section of the guide.
func guideRows(t *testing.T) []guideRow {
	t.Helper()
	data, err := os.ReadFile(guideFile)
	if err != nil {
		t.Fatal(err)
	}
	_, text, found := strings.Cut(string(data), "\n"+guideSection+"\n")
	if !found {
		t.Fatalf("section %q not found in %s", guideSection, guideFile)
	}
	if loc := guideNextHeadingRe.FindStringIndex(text); loc != nil {
		text = text[:loc[0]]
	}
	var rows []guideRow
	table, column := "", -1 // set by the header line of the table being read
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "|") {
			table, column = "", -1
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		switch {
		case table == "": // header line
			column = slices.Index(cells, "Cmdlets")
			switch {
			case cells[0] == "Role":
				table = builtinTable
			case slices.Contains(cells, "The built-in role can also"):
				table = customTable
			default:
				table = readTable
			}
			if column < 0 {
				t.Fatalf("table of %q without a Cmdlets column: %s", guideSection, line)
			}
		case strings.HasPrefix(cells[0], "---"):
		default:
			row := guideRow{table: table, name: strings.Trim(cells[0], "*`")}
			for _, m := range guideTokenRe.FindAllStringSubmatch(cells[column], -1) {
				row.tokens = append(row.tokens, m[1])
			}
			if table != builtinTable {
				row.from = strings.Trim(cells[1], "*")
			}
			if len(row.tokens) == 0 {
				t.Errorf("%q has no cmdlet in its Cmdlets cell: %s", row.name, line)
			}
			rows = append(rows, row)
		}
	}
	return rows
}

// TestGuideCoversEveryBridgeCmdlet: the tables of the authentication guide are the
// reference of the rights the provider needs. Each cmdlet the bridge scripts run is
// held by one built-in role or by custom roles, a table never names a cmdlet the
// bridge no longer runs, the custom roles keep exactly the cmdlets of their nouns
// that no built-in role of the guide holds, and the read role keeps Get- only.
func TestGuideCoversEveryBridgeCmdlet(t *testing.T) {
	rows := guideRows(t)
	bridge := bridgeCmdlets(t)
	noun := func(c string) string { return c[strings.Index(c, "-")+1:] }
	// covers lists the cmdlets of the bridge that a token stands for.
	covers := func(token string) []string {
		var out []string
		for _, c := range bridge {
			if c == token || (strings.HasPrefix(token, "*-") && noun(c) == noun(token)) {
				out = append(out, c)
			}
		}
		return out
	}

	builtin := map[string][]string{}       // bridge cmdlet -> built-in roles holding it
	custom := map[string]map[string]bool{} // bridge cmdlet kept by custom roles -> their parents
	customNouns := map[string]bool{}       // nouns of the custom roles
	roleManagement := map[string]bool{}    // bridge cmdlets of the Role Management row
	tables := map[string]bool{}
	for _, row := range rows {
		tables[row.table] = true
		if row.name == roleManagementRole {
			tables[roleManagementRole] = true
		}
		for _, token := range row.tokens {
			cmdlets := covers(token)
			if len(cmdlets) == 0 {
				t.Errorf("%q names %s, which the bridge does not run (stale or mistyped)", row.name, token)
			}
			if row.table == readTable && !strings.HasPrefix(token, "Get-") {
				t.Errorf("read role %q keeps %s: only Get- cmdlets", row.name, token)
			}
			for _, c := range cmdlets {
				switch row.table {
				case builtinTable:
					builtin[c] = append(builtin[c], row.name)
					if row.name == roleManagementRole {
						roleManagement[c] = true
					}
				case customTable:
					if custom[c] == nil {
						custom[c] = map[string]bool{}
					}
					custom[c][row.from] = true
					customNouns[noun(c)] = true
				}
			}
		}
	}
	for _, table := range []string{builtinTable, customTable, readTable, roleManagementRole} {
		if !tables[table] {
			t.Errorf("no row for %s in the section %q", table, guideSection)
		}
	}

	for c, parents := range splitCmdlets {
		for _, parent := range parents {
			if !custom[c][parent] {
				t.Errorf("no custom role from %q keeps %s", parent, c)
			}
		}
	}

	var uncovered []string
	for _, c := range bridge {
		if len(builtin[c]) == 0 && custom[c] == nil {
			uncovered = append(uncovered, c)
		}
		if len(builtin[c]) > 1 {
			t.Errorf("%s is held by several built-in roles of the guide: %v", c, builtin[c])
		}
		if len(builtin[c]) > 0 && custom[c] != nil && !guideOverlapAllowed[c] {
			t.Errorf("%s is held by the built-in role %q and by a custom role", c, builtin[c][0])
		}
		if len(builtin[c]) == 0 && custom[c] == nil && customNouns[noun(c)] {
			t.Errorf("the custom roles hold %s but not %s, which the bridge runs", noun(c), c)
		}
		if roleManagementNouns[noun(c)] != roleManagement[c] {
			t.Errorf("%s: the %s row must hold exactly the cmdlets of the RBAC nouns",
				c, roleManagementRole)
		}
	}
	if len(uncovered) > 0 {
		t.Errorf("no role of the guide holds these cmdlets the bridge runs (add them to %q in %s):\n%s",
			guideSection, guideFile, strings.Join(uncovered, "\n"))
	}
}
