package resource_dashboard

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	bronto "terraform-provider-bronto/internal"
	tfutil "terraform-provider-bronto/internal/provider/tfutil"
)

var (
	_ resource.Resource                   = &dashboardResource{}
	_ resource.ResourceWithConfigure      = &dashboardResource{}
	_ resource.ResourceWithImportState    = &dashboardResource{}
	_ resource.ResourceWithValidateConfig = &dashboardResource{}
)

func NewDashboardResource() resource.Resource {
	return &dashboardResource{}
}

type dashboardResource struct {
	client *bronto.Client
}

func (r *dashboardResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dashboard"
}

func (r *dashboardResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = DashboardResourceSchema(ctx)
}

func (r *dashboardResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*bronto.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *bronto.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *dashboardResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan DashboardModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createReq := bronto.CreateDashboardRequest{Name: plan.Name.ValueString()}

	body, err := json.Marshal(createReq)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to Create Resource",
			"An unexpected error occurred while encoding the create request. JSON Error: "+err.Error(),
		)
		return
	}

	httpResp, err := r.client.CreateRequest(ctx, body, "/dashboards")
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to Create Resource",
			"An unexpected error occurred while calling the create API. Error: "+err.Error(),
		)
		return
	}

	created, err := bronto.DecodeDashboard(httpResp)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to Create Resource",
			"An unexpected error occurred while parsing the resource creation response. JSON Error: "+err.Error(),
		)
		return
	}

	// The create endpoint doesn't accept widget_ids, so attach any
	// configured widgets with a follow-up append call.
	widgetIds, diags := extractStringSet(ctx, plan.WidgetIds)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if len(widgetIds) > 0 {
		if err := r.appendWidgets(ctx, created.Id, widgetIds); err != nil {
			resp.Diagnostics.AddError(
				"Unable to Create Resource",
				"An unexpected error occurred while attaching widgets to the new dashboard. Error: "+err.Error(),
			)
			return
		}
	}

	// The create endpoint doesn't accept tags either; the only way to set
	// them is one /tags API call per key.
	desiredTags, diags := tfutil.DesiredTags(ctx, plan.Tags, r.client.DefaultTags)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if len(desiredTags) > 0 {
		if err := r.client.SyncTags(ctx, "dashboard", created.Id, nil, desiredTags); err != nil {
			resp.Diagnostics.AddError(
				"Unable to Create Resource",
				"An unexpected error occurred while applying tags to the new dashboard. Error: "+err.Error(),
			)
			return
		}
	}

	// The create endpoint ignores widget_layouts too, so set the layout
	// last, once the widgets it positions are attached. When widget_layouts
	// isn't configured the plan leaves it unknown, and the new dashboard
	// keeps the API's default (empty) layout.
	layoutConfigured := !plan.WidgetLayouts.IsNull() && !plan.WidgetLayouts.IsUnknown()
	if layoutConfigured {
		resp.Diagnostics.Append(r.patchLayout(ctx, created.Id, plan.WidgetLayouts)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if len(widgetIds) > 0 || len(desiredTags) > 0 || layoutConfigured {
		created, err = r.getDashboard(ctx, created.Id)
		if err != nil {
			resp.Diagnostics.AddError(
				"Unable to Create Resource",
				"An unexpected error occurred while reading back the dashboard after attaching widgets, layout and tags. Error: "+err.Error(),
			)
			return
		}
	}

	resp.Diagnostics.Append(populateModel(ctx, &plan, created)...)
	resp.Diagnostics.Append(tfutil.PopulateTags(ctx, &plan.Tags, &plan.TagsAll, plan.Tags, created.Tags, r.client.DefaultTags)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dashboardResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data DashboardModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	d, err := r.getDashboard(ctx, data.Id.ValueString())
	if err != nil {
		if bronto.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Unable to Read Resource",
			"An unexpected error occurred while calling the read API. Error: "+err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(populateModel(ctx, &data, d)...)
	resp.Diagnostics.Append(tfutil.PopulateTags(ctx, &data.Tags, &data.TagsAll, types.MapNull(types.StringType), d.Tags, r.client.DefaultTags)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *dashboardResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan DashboardModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state DashboardModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	dashboardId := state.Id.ValueString()

	// PATCH only accepts one of {name} or {layout} per call, so the name
	// and the layout are separate requests. Both respond 204 No Content, so
	// they use PatchNoContentRequest, not UpdateRequest. The layout goes
	// after the widget changes, so it can position widgets added in this
	// same apply.
	if !plan.Name.Equal(state.Name) {
		body, err := json.Marshal(bronto.PatchDashboardNameRequest{Name: plan.Name.ValueString()})
		if err != nil {
			resp.Diagnostics.AddError(
				"Unable to Update Resource",
				"An unexpected error occurred while encoding the name update request. JSON Error: "+err.Error(),
			)
			return
		}
		if err := r.client.PatchNoContentRequest(ctx, body, "/dashboards/"+dashboardId); err != nil {
			resp.Diagnostics.AddError(
				"Unable to Update Resource",
				"An unexpected error occurred while updating the dashboard name. Error: "+err.Error(),
			)
			return
		}
	}

	// An unknown plan value must never be read as "no widgets", or every
	// widget would be detached. UseStateForUnknown should prevent it, but
	// skip reconciliation rather than rely on that alone.
	if !plan.WidgetIds.IsUnknown() && !plan.WidgetIds.Equal(state.WidgetIds) {
		currentWidgetIds, diags := extractStringSet(ctx, state.WidgetIds)
		resp.Diagnostics.Append(diags...)
		desiredWidgetIds, diags2 := extractStringSet(ctx, plan.WidgetIds)
		resp.Diagnostics.Append(diags2...)
		if resp.Diagnostics.HasError() {
			return
		}

		toAdd, toRemove := diffStringSets(currentWidgetIds, desiredWidgetIds)

		if len(toAdd) > 0 {
			if err := r.appendWidgets(ctx, dashboardId, toAdd); err != nil {
				resp.Diagnostics.AddError(
					"Unable to Update Resource",
					"An unexpected error occurred while attaching widgets to the dashboard. Error: "+err.Error(),
				)
				return
			}
		}

		for _, widgetId := range toRemove {
			if err := r.client.DeleteRequest(ctx, "/dashboards/"+dashboardId+"/widgets/"+widgetId); err != nil && !bronto.IsNotFound(err) {
				resp.Diagnostics.AddError(
					"Unable to Update Resource",
					fmt.Sprintf("An unexpected error occurred while removing widget %q from the dashboard. Error: %s", widgetId, err.Error()),
				)
				return
			}
		}
	}

	// Only send the layout when it's set in config and has changed. If it
	// isn't set, UseStateForUnknown carries the prior layout into the plan,
	// so it compares equal and whatever the API has (e.g. a UI arrangement)
	// is left alone.
	if !plan.WidgetLayouts.IsNull() && !plan.WidgetLayouts.IsUnknown() && !plan.WidgetLayouts.Equal(state.WidgetLayouts) {
		resp.Diagnostics.Append(r.patchLayout(ctx, dashboardId, plan.WidgetLayouts)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	// Always reconcile tags, even if plan.Tags == state.Tags: SyncTags is a
	// no-op (zero API calls) when nothing's actually changed, but this way
	// a default_tags change on the provider also gets picked up whenever
	// this resource is updated for any other reason, not just when its own
	// tags change.
	//
	// currentTags MUST come from state.TagsAll (the full set last read from
	// the API), not state.Tags (now only "own" tags, excluding anything
	// matched to a default - see tfutil.PopulateTags). Diffing against state.Tags
	// would make every default-contributed key look new on every update,
	// since it was never in state.Tags to begin with, and SyncTags would
	// try to re-create a tag that already exists (409 Conflict).
	currentTags, diags := tfutil.ExtractStringMap(ctx, state.TagsAll)
	resp.Diagnostics.Append(diags...)
	desiredTags, diags2 := tfutil.DesiredTags(ctx, plan.Tags, r.client.DefaultTags)
	resp.Diagnostics.Append(diags2...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.SyncTags(ctx, "dashboard", dashboardId, currentTags, desiredTags); err != nil {
		resp.Diagnostics.AddError(
			"Unable to Update Resource",
			"An unexpected error occurred while syncing dashboard tags. Error: "+err.Error(),
		)
		return
	}

	updated, err := r.getDashboard(ctx, dashboardId)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to Update Resource",
			"An unexpected error occurred while reading back the updated dashboard. Error: "+err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(populateModel(ctx, &plan, updated)...)
	resp.Diagnostics.Append(tfutil.PopulateTags(ctx, &plan.Tags, &plan.TagsAll, plan.Tags, updated.Tags, r.client.DefaultTags)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dashboardResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data DashboardModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteRequest(ctx, "/dashboards/"+data.Id.ValueString())
	if err != nil && !bronto.IsNotFound(err) {
		resp.Diagnostics.AddError(
			"Unable to Delete Resource",
			"An unexpected error occurred while calling the delete API. Error: "+err.Error(),
		)
		return
	}
}

// ValidateConfig checks widget_layouts entries (see the schema for why
// this isn't done with attribute validators) and checks them against
// widget_ids. The API stores the layout separately from the widget list
// and doesn't check one against the other, so a typo'd or stale widget_id
// would be accepted silently. Values that aren't known yet (e.g. IDs of
// widgets created in the same apply) are skipped.
func (r *dashboardResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var layouts, widgetIds types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("widget_layouts"), &layouts)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("widget_ids"), &widgetIds)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validateWidgetLayouts(layouts, widgetIds)...)
}

func validateWidgetLayouts(layouts, widgetIds types.Set) diag.Diagnostics {
	var diags diag.Diagnostics

	if layouts.IsNull() || layouts.IsUnknown() {
		return diags
	}

	// knownIds is nil, meaning "don't check membership", unless widget_ids
	// is set in config and fully known.
	var knownIds map[string]bool
	if !widgetIds.IsNull() && !widgetIds.IsUnknown() {
		knownIds = make(map[string]bool)
		for _, v := range widgetIds.Elements() {
			id, ok := v.(types.String)
			if !ok || id.IsUnknown() {
				knownIds = nil
				break
			}
			knownIds[id.ValueString()] = true
		}
	}

	seen := make(map[string]bool)
	for _, v := range layouts.Elements() {
		obj, ok := v.(types.Object)
		if !ok || obj.IsUnknown() || obj.IsNull() {
			continue
		}
		attrs := obj.Attributes()

		for _, name := range []string{"x", "y", "w", "h"} {
			coord, ok := attrs[name].(types.Float64)
			if !ok || coord.IsUnknown() {
				continue
			}
			if coord.IsNull() {
				diags.AddAttributeError(
					path.Root("widget_layouts"),
					"Missing Widget Layout Value",
					fmt.Sprintf("Every widget_layouts entry needs a value for %s.", name),
				)
			} else if coord.ValueFloat64() < 0 {
				diags.AddAttributeError(
					path.Root("widget_layouts"),
					"Invalid Widget Layout Value",
					fmt.Sprintf("widget_layouts %s must be at least 0, got %v.", name, coord.ValueFloat64()),
				)
			}
		}

		id, ok := attrs["widget_id"].(types.String)
		if !ok || id.IsUnknown() {
			continue
		}
		if id.IsNull() {
			diags.AddAttributeError(
				path.Root("widget_layouts"),
				"Missing Widget Layout Value",
				"Every widget_layouts entry needs a widget_id.",
			)
			continue
		}
		widgetId := id.ValueString()

		if seen[widgetId] {
			diags.AddAttributeError(
				path.Root("widget_layouts"),
				"Duplicate Widget Layout",
				fmt.Sprintf("widget_layouts has more than one entry for widget %q. Each widget can only have one position.", widgetId),
			)
		}
		seen[widgetId] = true

		if knownIds != nil && !knownIds[widgetId] {
			diags.AddAttributeError(
				path.Root("widget_layouts"),
				"Widget Layout For Unattached Widget",
				fmt.Sprintf("widget_layouts has an entry for widget %q, which is not in widget_ids. Add the widget to widget_ids or remove its layout entry.", widgetId),
			)
		}
	}

	return diags
}

func (r *dashboardResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *dashboardResource) getDashboard(ctx context.Context, id string) (bronto.Dashboard, error) {
	httpResp, err := r.client.ReadRequest(ctx, "/dashboards/"+id)
	if err != nil {
		return bronto.Dashboard{}, err
	}
	return bronto.DecodeDashboard(httpResp)
}

// patchLayout replaces the dashboard's stored layout with the given
// widget_layouts set.
func (r *dashboardResource) patchLayout(ctx context.Context, dashboardId string, layouts types.Set) diag.Diagnostics {
	var diags diag.Diagnostics

	widgetLayouts, extractDiags := extractWidgetLayouts(ctx, layouts)
	diags.Append(extractDiags...)
	if diags.HasError() {
		return diags
	}

	body, err := json.Marshal(bronto.PatchDashboardLayoutRequest{
		Layout: bronto.DashboardLayout{WidgetLayouts: widgetLayouts},
	})
	if err != nil {
		diags.AddError(
			"Unable to Update Dashboard Layout",
			"An unexpected error occurred while encoding the layout update request. JSON Error: "+err.Error(),
		)
		return diags
	}
	if err := r.client.PatchNoContentRequest(ctx, body, "/dashboards/"+dashboardId); err != nil {
		diags.AddError(
			"Unable to Update Dashboard Layout",
			"An unexpected error occurred while updating the dashboard layout. Error: "+err.Error(),
		)
	}
	return diags
}

func (r *dashboardResource) appendWidgets(ctx context.Context, dashboardId string, widgetIds []string) error {
	body, err := json.Marshal(bronto.AppendDashboardWidgetsRequest{WidgetIds: widgetIds})
	if err != nil {
		return err
	}
	return r.client.PostNoContentRequest(ctx, body, "/dashboards/"+dashboardId+"/widgets")
}

// populateModel maps an API dashboard response onto the Terraform model,
// including the id, so it can be used from Create, Read, and Update.
func populateModel(ctx context.Context, data *DashboardModel, d bronto.Dashboard) diag.Diagnostics {
	var diags diag.Diagnostics

	data.Id = types.StringValue(d.Id)
	data.Name = types.StringValue(d.Name)

	if d.Description == "" {
		data.Description = types.StringNull()
	} else {
		data.Description = types.StringValue(d.Description)
	}

	widgetIds := make([]string, 0, len(d.Widgets))
	for _, w := range d.Widgets {
		widgetIds = append(widgetIds, w.Id)
	}
	widgetIdsVal, widgetDiags := stringSetValue(ctx, widgetIds)
	diags.Append(widgetDiags...)
	data.WidgetIds = widgetIdsVal

	var widgetLayouts []bronto.WidgetLayout
	if d.Layout != nil {
		widgetLayouts = d.Layout.WidgetLayouts
	}
	layoutVal, layoutDiags := widgetLayoutsValue(ctx, widgetLayouts)
	diags.Append(layoutDiags...)
	data.WidgetLayouts = layoutVal

	return diags
}

func extractStringSet(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	var diags diag.Diagnostics

	if set.IsNull() || set.IsUnknown() {
		return nil, diags
	}

	var values []string
	diags.Append(set.ElementsAs(ctx, &values, false)...)
	return values, diags
}

// extractWidgetLayouts converts the widget_layouts set into the API's form.
// It always returns a non-nil slice, because the API rejects a layout whose
// widget_layouts is null.
func extractWidgetLayouts(ctx context.Context, set types.Set) ([]bronto.WidgetLayout, diag.Diagnostics) {
	var diags diag.Diagnostics
	result := []bronto.WidgetLayout{}

	if set.IsNull() || set.IsUnknown() {
		return result, diags
	}

	var models []WidgetLayoutModel
	diags.Append(set.ElementsAs(ctx, &models, false)...)
	for _, m := range models {
		result = append(result, bronto.WidgetLayout{
			Id: m.WidgetId.ValueString(),
			X:  m.X.ValueFloat64(),
			Y:  m.Y.ValueFloat64(),
			W:  m.W.ValueFloat64(),
			H:  m.H.ValueFloat64(),
		})
	}
	return result, diags
}

// widgetLayoutsValue converts the API's layout into the widget_layouts set,
// normalizing "no layout" to an empty (not null) set for the same reason as
// stringSetValue.
func widgetLayoutsValue(ctx context.Context, layouts []bronto.WidgetLayout) (types.Set, diag.Diagnostics) {
	models := make([]WidgetLayoutModel, 0, len(layouts))
	for _, l := range layouts {
		models = append(models, WidgetLayoutModel{
			WidgetId: types.StringValue(l.Id),
			X:        types.Float64Value(l.X),
			Y:        types.Float64Value(l.Y),
			W:        types.Float64Value(l.W),
			H:        types.Float64Value(l.H),
		})
	}
	return types.SetValueFrom(ctx, widgetLayoutObjectType, models)
}

// stringSetValue converts a []string into a types.Set, normalizing a nil
// slice to an empty (but non-null) set first. types.SetValueFrom on its own
// maps a nil slice to a null set, which would make these Optional+Computed
// attributes flip between null and an empty set depending on whether the
// API responds with an absent field or an empty array for the same "no
// values" state - exactly the kind of inconsistency that broke
// login_methods on the user resource.
func stringSetValue(ctx context.Context, values []string) (types.Set, diag.Diagnostics) {
	if values == nil {
		values = []string{}
	}
	return types.SetValueFrom(ctx, types.StringType, values)
}
