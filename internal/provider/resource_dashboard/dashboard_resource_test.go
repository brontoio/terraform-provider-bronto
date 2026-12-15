package resource_dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	bronto "terraform-provider-bronto/internal"
)

func TestPopulateModelMapsAllFields(t *testing.T) {
	ctx := context.Background()

	d := bronto.Dashboard{
		Id:          "dash-1",
		Name:        "Application Performance Dashboard",
		Description: "Overview of application metrics and performance indicators",
		Widgets: []bronto.Widget{
			{Id: "widget-1"},
			{Id: "widget-2"},
		},
		Layout: &bronto.DashboardLayout{WidgetLayouts: []bronto.WidgetLayout{
			{Id: "widget-1", X: 0, Y: 0, W: 6, H: 4},
			{Id: "widget-2", X: 6, Y: 0, W: 6, H: 4.5},
		}},
		Tags: map[string]string{"team": "observability"},
	}

	var data DashboardModel
	diags := populateModel(ctx, &data, d)
	if diags.HasError() {
		t.Fatalf("populateModel: %v", diags)
	}

	if data.Id.ValueString() != "dash-1" {
		t.Errorf("Id = %s", data.Id.ValueString())
	}
	if data.Name.ValueString() != "Application Performance Dashboard" {
		t.Errorf("Name = %s", data.Name.ValueString())
	}
	if data.Description.ValueString() != "Overview of application metrics and performance indicators" {
		t.Errorf("Description = %s", data.Description.ValueString())
	}

	var widgetIds []string
	data.WidgetIds.ElementsAs(ctx, &widgetIds, false)
	if len(widgetIds) != 2 {
		t.Errorf("WidgetIds = %v, want 2 elements", widgetIds)
	}

	var layouts []WidgetLayoutModel
	data.WidgetLayouts.ElementsAs(ctx, &layouts, false)
	if len(layouts) != 2 {
		t.Fatalf("WidgetLayouts = %v, want 2 elements", layouts)
	}
	byId := map[string]WidgetLayoutModel{}
	for _, l := range layouts {
		byId[l.WidgetId.ValueString()] = l
	}
	if l := byId["widget-2"]; l.X.ValueFloat64() != 6 || l.W.ValueFloat64() != 6 || l.H.ValueFloat64() != 4.5 {
		t.Errorf("widget-2 layout = %+v", l)
	}
}

func TestPopulateModelNoWidgetsOrLayoutIsEmptyNotNull(t *testing.T) {
	var data DashboardModel
	diags := populateModel(context.Background(), &data, bronto.Dashboard{Id: "dash-1", Name: "Empty"})
	if diags.HasError() {
		t.Fatalf("populateModel: %v", diags)
	}

	if data.WidgetIds.IsNull() {
		t.Errorf("WidgetIds should be an empty set, not null, when there are no widgets")
	}
	if data.WidgetLayouts.IsNull() || len(data.WidgetLayouts.Elements()) != 0 {
		t.Errorf("WidgetLayouts should be an empty set, not null, when there is no layout, got %v", data.WidgetLayouts)
	}
	if !data.Description.IsNull() {
		t.Errorf("Description should be null when the API returns empty, got %q", data.Description.ValueString())
	}
}

func TestExtractStringSetNull(t *testing.T) {
	values, diags := extractStringSet(context.Background(), types.SetNull(types.StringType))
	if diags.HasError() {
		t.Fatalf("extractStringSet: %v", diags)
	}
	if values != nil {
		t.Errorf("expected nil for a null set, got %v", values)
	}
}

// The API rejects {"widget_layouts": null}, so an empty or null set must
// still encode as an empty JSON array.
func TestPatchLayoutBodyNeverSendsNull(t *testing.T) {
	for name, set := range map[string]types.Set{
		"null":  types.SetNull(widgetLayoutObjectType),
		"empty": mustLayouts(t),
	} {
		layouts, diags := extractWidgetLayouts(context.Background(), set)
		if diags.HasError() {
			t.Fatalf("%s: extractWidgetLayouts: %v", name, diags)
		}
		body, _ := json.Marshal(bronto.PatchDashboardLayoutRequest{Layout: bronto.DashboardLayout{WidgetLayouts: layouts}})
		if string(body) != `{"layout":{"widget_layouts":[]}}` {
			t.Errorf("%s: body = %s", name, body)
		}
	}
}

// Without UseStateForUnknown, unconfigured widget_ids / widget_layouts go
// unknown on every update.
func TestSchemaKeepsStateForUnknownWidgetsAndLayout(t *testing.T) {
	s := DashboardResourceSchema(context.Background())

	if _, ok := s.Attributes["layout_metric_ids"]; ok {
		t.Errorf("layout_metric_ids should be removed: the API no longer accepts or returns metric_ids")
	}

	ids, ok := s.Attributes["widget_ids"].(schema.SetAttribute)
	if !ok || len(ids.PlanModifiers) == 0 {
		t.Errorf("widget_ids needs a UseStateForUnknown plan modifier")
	}
	// Must stay a plain SetAttribute: as a SetNestedAttribute, removing it
	// from config makes every plan show a no-op update.
	layouts, ok := s.Attributes["widget_layouts"].(schema.SetAttribute)
	if !ok {
		t.Fatalf("widget_layouts should be a schema.SetAttribute of objects, got %T", s.Attributes["widget_layouts"])
	}
	if len(layouts.PlanModifiers) == 0 {
		t.Errorf("widget_layouts needs a UseStateForUnknown plan modifier")
	}
}

// PATCH /dashboards/{id} responds 204, which a rename must
// treat as success and then save the new name.
func TestUpdateRenameAcceptsNoContent(t *testing.T) {
	api := newFakeDashboardAPI(t, "dash-1")
	api.name = "old"
	_, client := api.start()
	r := &dashboardResource{client: client}

	state := dashboardModel(t, "old", nil, mustLayouts(t))
	plan := state
	plan.Name = types.StringValue("new")

	got := runUpdate(t, r, state, plan)

	if got.Name.ValueString() != "new" {
		t.Errorf("Name = %q, want %q", got.Name.ValueString(), "new")
	}
	if api.name != "new" {
		t.Errorf("API name = %q, want %q", api.name, "new")
	}
}

// widget_layouts isn't in config, and a widget is added. With
// UseStateForUnknown the plan carries the prior layout, so Update must add
// the widget and not touch the layout.
func TestUpdateAddWidgetWithoutLayoutConfigured(t *testing.T) {
	ctx := context.Background()
	api := newFakeDashboardAPI(t, "dash-1")
	api.name = "example"
	api.widgetIds = []string{"widget-1"}
	api.layout = []bronto.WidgetLayout{{Id: "widget-1", W: 6, H: 4}}
	_, client := api.start()
	r := &dashboardResource{client: client}

	state := dashboardModel(t, "example", []string{"widget-1"}, mustLayouts(t, bronto.WidgetLayout{Id: "widget-1", W: 6, H: 4}))
	plan := state
	plan.WidgetIds = mustStringSet(t, "widget-1", "widget-2")

	got := runUpdate(t, r, state, plan)

	if layouts := api.patchedLayouts(); len(layouts) != 0 {
		t.Errorf("expected no layout PATCH, got %v", layouts)
	}
	var ids []string
	got.WidgetIds.ElementsAs(ctx, &ids, false)
	if len(ids) != 2 {
		t.Errorf("WidgetIds = %v, want widget-1 and widget-2", ids)
	}
	if !got.WidgetLayouts.Equal(state.WidgetLayouts) {
		t.Errorf("WidgetLayouts changed: %v", got.WidgetLayouts)
	}
}

// Defensive: even if the plan has widget_ids / widget_layouts unknown (the
// pre-fix behaviour), Update must not detach widgets or send a layout.
func TestUpdateUnknownWidgetsAndLayoutAreLeftAlone(t *testing.T) {
	api := newFakeDashboardAPI(t, "dash-1")
	api.name = "old"
	api.widgetIds = []string{"widget-1"}
	_, client := api.start()
	r := &dashboardResource{client: client}

	state := dashboardModel(t, "old", []string{"widget-1"}, mustLayouts(t))
	plan := state
	plan.Name = types.StringValue("new")
	plan.WidgetIds = types.SetUnknown(types.StringType)
	plan.WidgetLayouts = types.SetUnknown(widgetLayoutObjectType)

	runUpdate(t, r, state, plan)

	if layouts := api.patchedLayouts(); len(layouts) != 0 {
		t.Errorf("expected no layout PATCH, got %v", layouts)
	}
	if api.requestIndex(http.MethodDelete) != -1 {
		t.Errorf("expected no widget removals, got requests %v", api.requests)
	}
}

func TestUpdateChangedLayoutIsSentAfterWidgetsAreAdded(t *testing.T) {
	api := newFakeDashboardAPI(t, "dash-1")
	api.name = "example"
	api.widgetIds = []string{"widget-1"}
	_, client := api.start()
	r := &dashboardResource{client: client}

	state := dashboardModel(t, "example", []string{"widget-1"}, mustLayouts(t))
	plan := state
	plan.WidgetIds = mustStringSet(t, "widget-1", "widget-2")
	plan.WidgetLayouts = mustLayouts(t,
		bronto.WidgetLayout{Id: "widget-1", X: 0, Y: 0, W: 6, H: 4},
		bronto.WidgetLayout{Id: "widget-2", X: 6, Y: 0, W: 6, H: 4},
	)

	got := runUpdate(t, r, state, plan)

	layouts := api.patchedLayouts()
	if len(layouts) != 1 {
		t.Fatalf("expected one layout PATCH, got %v", layouts)
	}
	if !strings.Contains(layouts[0], `"id":"widget-2"`) || !strings.Contains(layouts[0], `"x":6`) {
		t.Errorf("layout PATCH body = %s", layouts[0])
	}
	appendIdx := api.requestIndex("POST /dashboards/dash-1/widgets")
	patchIdx := api.requestIndex("PATCH /dashboards/dash-1")
	if appendIdx == -1 || patchIdx < appendIdx {
		t.Errorf("layout must be sent after widgets are appended, got requests %v", api.requests)
	}
	if !got.WidgetLayouts.Equal(plan.WidgetLayouts) {
		t.Errorf("WidgetLayouts = %v, want %v", got.WidgetLayouts, plan.WidgetLayouts)
	}
}

func TestCreateWithLayoutPatchesAfterAppendingWidgets(t *testing.T) {
	api := newFakeDashboardAPI(t, "dash-1")
	_, client := api.start()
	r := &dashboardResource{client: client}

	plan := dashboardModel(t, "example", []string{"widget-1"},
		mustLayouts(t, bronto.WidgetLayout{Id: "widget-1", X: 1, Y: 2, W: 3, H: 4}))
	plan.Id = types.StringUnknown()

	got := runCreate(t, r, plan)

	createBody := api.bodies[api.requestIndex("POST /dashboards")]
	if strings.Contains(createBody, "layout") {
		t.Errorf("create body should not include a layout, got %s", createBody)
	}
	appendIdx := api.requestIndex("POST /dashboards/dash-1/widgets")
	patchIdx := api.requestIndex("PATCH /dashboards/dash-1")
	if appendIdx == -1 || patchIdx < appendIdx {
		t.Errorf("layout must be sent after widgets are appended, got requests %v", api.requests)
	}
	if !got.WidgetLayouts.Equal(plan.WidgetLayouts) {
		t.Errorf("WidgetLayouts = %v, want %v", got.WidgetLayouts, plan.WidgetLayouts)
	}
}

func TestCreateWithoutLayoutSendsNoLayout(t *testing.T) {
	api := newFakeDashboardAPI(t, "dash-1")
	_, client := api.start()
	r := &dashboardResource{client: client}

	plan := dashboardModel(t, "example", []string{"widget-1"}, types.SetUnknown(widgetLayoutObjectType))
	plan.Id = types.StringUnknown()

	got := runCreate(t, r, plan)

	if layouts := api.patchedLayouts(); len(layouts) != 0 {
		t.Errorf("expected no layout PATCH, got %v", layouts)
	}
	if got.WidgetLayouts.IsUnknown() || got.WidgetLayouts.IsNull() {
		t.Errorf("WidgetLayouts should be read back as a known set, got %v", got.WidgetLayouts)
	}
}

func TestValidateWidgetLayouts(t *testing.T) {
	unknownIdLayout := types.SetValueMust(widgetLayoutObjectType, []attr.Value{
		types.ObjectValueMust(widgetLayoutObjectType.AttrTypes, map[string]attr.Value{
			"widget_id": types.StringUnknown(),
			"x":         types.Float64Value(0), "y": types.Float64Value(0),
			"w": types.Float64Value(1), "h": types.Float64Value(1),
		}),
	})

	nullCoordLayout := types.SetValueMust(widgetLayoutObjectType, []attr.Value{
		types.ObjectValueMust(widgetLayoutObjectType.AttrTypes, map[string]attr.Value{
			"widget_id": types.StringValue("a"),
			"x":         types.Float64Value(0), "y": types.Float64Value(0),
			"w": types.Float64Value(1), "h": types.Float64Null(),
		}),
	})

	tests := []struct {
		name      string
		layouts   types.Set
		widgetIds types.Set
		wantError string
	}{
		{"not set", types.SetNull(widgetLayoutObjectType), mustStringSet(t, "a"), ""},
		{"all attached", mustLayouts(t, bronto.WidgetLayout{Id: "a"}), mustStringSet(t, "a", "b"), ""},
		{"not attached", mustLayouts(t, bronto.WidgetLayout{Id: "c"}), mustStringSet(t, "a"), "not in widget_ids"},
		{"duplicate", mustLayouts(t, bronto.WidgetLayout{Id: "a"}, bronto.WidgetLayout{Id: "a", X: 1}), mustStringSet(t, "a"), "more than one entry"},
		{"widget_ids not set", mustLayouts(t, bronto.WidgetLayout{Id: "c"}), types.SetNull(types.StringType), ""},
		{"widget_ids unknown", mustLayouts(t, bronto.WidgetLayout{Id: "c"}), types.SetUnknown(types.StringType), ""},
		{"a widget_id in widget_ids unknown", mustLayouts(t, bronto.WidgetLayout{Id: "c"}),
			types.SetValueMust(types.StringType, []attr.Value{types.StringValue("a"), types.StringUnknown()}), ""},
		{"a layout widget_id unknown", unknownIdLayout, mustStringSet(t, "a"), ""},
		{"negative coordinate", mustLayouts(t, bronto.WidgetLayout{Id: "a", W: -1}), mustStringSet(t, "a"), "w must be at least 0"},
		{"null coordinate", nullCoordLayout, mustStringSet(t, "a"), "needs a value for h"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := validateWidgetLayouts(tt.layouts, tt.widgetIds)
			if tt.wantError == "" {
				if diags.HasError() {
					t.Errorf("unexpected error: %v", diags)
				}
				return
			}
			if !diags.HasError() || !strings.Contains(diags.Errors()[0].Detail(), tt.wantError) {
				t.Errorf("want error containing %q, got %v", tt.wantError, diags)
			}
		})
	}
}

// --- helpers ---

func dashboardModel(t *testing.T, name string, widgetIds []string, layouts types.Set) DashboardModel {
	t.Helper()
	return DashboardModel{
		Id:            types.StringValue("dash-1"),
		Name:          types.StringValue(name),
		Description:   types.StringNull(),
		WidgetIds:     mustStringSet(t, widgetIds...),
		WidgetLayouts: layouts,
		Tags:          types.MapNull(types.StringType),
		TagsAll:       types.MapValueMust(types.StringType, map[string]attr.Value{}),
	}
}

func mustStringSet(t *testing.T, values ...string) types.Set {
	t.Helper()
	set, diags := stringSetValue(context.Background(), values)
	if diags.HasError() {
		t.Fatalf("stringSetValue: %v", diags)
	}
	return set
}

func mustLayouts(t *testing.T, layouts ...bronto.WidgetLayout) types.Set {
	t.Helper()
	set, diags := widgetLayoutsValue(context.Background(), layouts)
	if diags.HasError() {
		t.Fatalf("widgetLayoutsValue: %v", diags)
	}
	return set
}

func emptyState(ctx context.Context, s schema.Schema) tfsdk.State {
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
}

func runUpdate(t *testing.T, r *dashboardResource, state, plan DashboardModel) DashboardModel {
	t.Helper()
	ctx := context.Background()
	s := DashboardResourceSchema(ctx)

	req := resource.UpdateRequest{Plan: tfsdk.Plan{Schema: s}, State: tfsdk.State{Schema: s}}
	if diags := req.Plan.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("setting plan: %v", diags)
	}
	if diags := req.State.Set(ctx, &state); diags.HasError() {
		t.Fatalf("setting state: %v", diags)
	}
	resp := resource.UpdateResponse{State: emptyState(ctx, s)}

	r.Update(ctx, req, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}

	var got DashboardModel
	resp.State.Get(ctx, &got)
	return got
}

func runCreate(t *testing.T, r *dashboardResource, plan DashboardModel) DashboardModel {
	t.Helper()
	ctx := context.Background()
	s := DashboardResourceSchema(ctx)

	req := resource.CreateRequest{Plan: tfsdk.Plan{Schema: s}}
	if diags := req.Plan.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("setting plan: %v", diags)
	}
	resp := resource.CreateResponse{State: emptyState(ctx, s)}

	r.Create(ctx, req, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}

	var got DashboardModel
	resp.State.Get(ctx, &got)
	return got
}
