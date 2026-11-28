package resources

import (
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// checkManagementScope refuses what Exchange refuses: a scope takes one family
// of filters (recipients, servers or databases) and, in the configuration
// family, one of the two filters. A scope created without any filter is
// refused too. An unknown value (another resource's output) cannot be judged
// at plan time. An update that leaves every filter out leaves them alone.
func checkManagementScope(config, _, state map[string]attr.Value) diag.Diagnostics {
	var diags diag.Diagnostics
	set := func(name string) bool {
		v, _ := config[name].(types.String)
		return !v.IsNull()
	}
	unknownValue := false
	for _, name := range []string{"recipient_restriction_filter", "recipient_root", "server_restriction_filter",
		"database_restriction_filter"} {
		if v, ok := config[name].(types.String); ok && v.IsUnknown() {
			unknownValue = true
		}
	}
	if unknownValue {
		return diags
	}
	recipients := set("recipient_restriction_filter") || set("recipient_root")
	servers, databases := set("server_restriction_filter"), set("database_restriction_filter")

	families := 0
	for _, used := range []bool{recipients, servers, databases} {
		if used {
			families++
		}
	}
	switch {
	case families > 1:
		diags.AddAttributeError(path.Root("name"), "A management scope takes one kind of filter",
			"Set either recipient_restriction_filter (with recipient_root), or server_restriction_filter, or "+
				"database_restriction_filter: Exchange refuses a scope that mixes them.")
	case state == nil && set("recipient_root") && !set("recipient_restriction_filter"):
		diags.AddAttributeError(path.Root("recipient_root"), "recipient_root needs recipient_restriction_filter",
			"New-ManagementScope takes a recipient root only together with a recipient filter: set "+
				"recipient_restriction_filter.")
	case families == 0 && state == nil:
		diags.AddAttributeError(path.Root("name"), "A management scope needs a filter",
			"Set recipient_restriction_filter, server_restriction_filter or database_restriction_filter.")
	}
	return diags
}
