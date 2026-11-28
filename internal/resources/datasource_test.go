package resources

import (
	"context"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/workplace-as-code/terraform-provider-msexchangeserver/internal/client"
)

// TestDataSourcesMirrorTheirResource checks every data source built from a
// resource: its key is the only argument, and its value type is the
// resource's, since Read copies the resource state as is.
func TestDataSourcesMirrorTheirResource(t *testing.T) {
	ctx := context.Background()
	adapted := 0
	for _, newDataSource := range DataSources() {
		d, ok := newDataSource().(*resourceDataSource)
		if !ok {
			continue // written by hand, such as the certificate data source
		}
		adapted++
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "msexchangeserver"}, &meta)
		t.Run(meta.TypeName, func(t *testing.T) {
			var resp datasource.SchemaResponse
			d.Schema(ctx, datasource.SchemaRequest{}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			for name, a := range resp.Schema.Attributes {
				if a.IsRequired() != (name == d.key) || (name != d.key && !a.IsComputed()) {
					t.Errorf("%s: required=%v computed=%v", name, a.IsRequired(), a.IsComputed())
				}
			}
			if _, ok := resp.Schema.Attributes[d.key].(dsschema.StringAttribute); !ok {
				t.Errorf("no %s attribute", d.key)
			}
			want := d.resourceSchema(ctx).Type().TerraformType(ctx)
			if got := resp.Schema.Type().TerraformType(ctx); !got.Equal(want) {
				t.Errorf("type differs from the resource:\n%s\n%s", got, want)
			}
		})
	}
	if adapted != len(allDataSourceResources()) {
		t.Fatalf("%d data sources for %d resources", adapted, len(allDataSourceResources()))
	}
}

// appearingResource is a resource whose object is found only from the
// appearAt-th read on (0: never), like an object created a moment ago on
// another domain controller.
type appearingResource struct {
	appearAt int
	reads    int
}

func (r *appearingResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "msexchangeserver_appearing"
}

func (r *appearingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{Attributes: map[string]schema.Attribute{
		"id":   schema.StringAttribute{Computed: true},
		"name": schema.StringAttribute{Required: true},
	}}
}

func (r *appearingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), req.ID)...)
}

func (r *appearingResource) Read(_ context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	r.reads++
	if r.appearAt == 0 || r.reads < r.appearAt {
		resp.State.RemoveResource(context.Background())
	}
}

func (r *appearingResource) Create(context.Context, resource.CreateRequest, *resource.CreateResponse) {
}
func (r *appearingResource) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {
}
func (r *appearingResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

// readAppearing runs the data source of an appearingResource on "TF-Test".
func readAppearing(t *testing.T, r *appearingResource) datasource.ReadResponse {
	t.Helper()
	return readAppearingWith(t, context.Background(), r)
}

// readAppearingWith is readAppearing with the context of the read.
func readAppearingWith(t *testing.T, ctx context.Context, r *appearingResource) datasource.ReadResponse {
	t.Helper()
	d := &resourceDataSource{resource: r, key: "name"}
	var s datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &s)
	typ := s.Schema.Type().TerraformType(ctx)
	config := tfsdk.Config{Schema: s.Schema, Raw: tftypes.NewValue(typ, map[string]tftypes.Value{
		"id": tftypes.NewValue(tftypes.String, nil), "name": tftypes.NewValue(tftypes.String, "TF-Test"),
	})}
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: s.Schema, Raw: tftypes.NewValue(typ, nil)}}
	d.Read(ctx, datasource.ReadRequest{Config: config}, &resp)
	return resp
}

// TestDataSourceWaitsForANewObject: run 5 of the v0.9.0 lab suite read a role
// group right after its creation and got "Object not found" (replication
// between domain controllers); the data source reads again before giving up.
func TestDataSourceWaitsForANewObject(t *testing.T) {
	saved := client.NotFoundWaits
	client.NotFoundWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { client.NotFoundWaits = saved })

	r := &appearingResource{appearAt: 3}
	resp := readAppearing(t, r)
	if resp.Diagnostics.HasError() {
		t.Fatalf("after %d reads: %v", r.reads, resp.Diagnostics)
	}
	if r.reads != 3 {
		t.Errorf("%d reads, want 3", r.reads)
	}
	var id types.String
	resp.Diagnostics.Append(resp.State.GetAttribute(context.Background(), path.Root("id"), &id)...)
	if id.ValueString() != "TF-Test" {
		t.Errorf("id = %s, want TF-Test", id)
	}
}

// TestDataSourceMissingObjectFailsAfterWaits: an object that never appears
// still fails with "Object not found", once every pause is spent.
func TestDataSourceMissingObjectFailsAfterWaits(t *testing.T) {
	saved := client.NotFoundWaits
	client.NotFoundWaits = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { client.NotFoundWaits = saved })

	r := &appearingResource{}
	resp := readAppearing(t, r)
	if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != "Object not found" {
		t.Fatalf("diagnostics %v, want Object not found", resp.Diagnostics)
	}
	if r.reads != len(client.NotFoundWaits)+1 {
		t.Errorf("%d reads, want %d", r.reads, len(client.NotFoundWaits)+1)
	}
}

// TestDataSourceCancelledReportsCancel: a read stopped by Ctrl+C or a timeout
// says so, instead of claiming that the object does not exist.
func TestDataSourceCancelledReportsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	resp := readAppearingWith(t, ctx, &appearingResource{})
	if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != "Read cancelled" {
		t.Fatalf("diagnostics %v, want Read cancelled", resp.Diagnostics)
	}
}
