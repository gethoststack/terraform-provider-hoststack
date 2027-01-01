package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// A data source shares its model with the resource, so a field added for the
// resource also needs an attribute here. 1.3.0 missed one and every read of
// hoststack_database failed. The release script runs this; it needs no API.
func TestDataSourceSchemasMatchTheirModels(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		source datasource.DataSource
		model  any
	}{
		"database":    {NewDatabaseDataSource(), &databaseModel{}},
		"environment": {NewEnvironmentDataSource(), &environmentModel{}},
		"machine":     {NewMachineDataSource(), &machineModel{}},
		"project":     {NewProjectDataSource(), &projectModel{}},
		"service":     {NewServiceDataSource(), &serviceDataModel{}},
	} {
		t.Run(name, func(t *testing.T) {
			var got datasource.SchemaResponse
			c.source.Schema(ctx, datasource.SchemaRequest{}, &got)
			object := got.Schema.Type().TerraformType(ctx).(tftypes.Object)
			values := map[string]tftypes.Value{}
			for attribute, typ := range object.AttributeTypes {
				values[attribute] = tftypes.NewValue(typ, nil)
			}
			config := tfsdk.Config{Schema: got.Schema, Raw: tftypes.NewValue(object, values)}
			if diags := config.Get(ctx, c.model); diags.HasError() {
				t.Fatalf("schema and model differ: %v", diags)
			}
		})
	}
}
