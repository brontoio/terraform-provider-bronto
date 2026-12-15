package internal

import (
	"encoding/json"
	"strings"
)

// DashboardLayout is the "layout" object on a dashboard: the position and
// size of each widget on the grid. GET /dashboards/{id} returns it, and
// PATCH /dashboards/{id} replaces it as a whole. The older metric_ids form
// of the layout was replaced by widget_layouts in 2024; PATCH now rejects a
// layout without widget_layouts and GET never returns metric_ids.
type DashboardLayout struct {
	WidgetLayouts []WidgetLayout `json:"widget_layouts"`
}

// WidgetLayout positions one widget on the dashboard grid. The API stores
// the coordinates as 32-bit floats.
type WidgetLayout struct {
	Id string  `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
	W  float64 `json:"w"`
	H  float64 `json:"h"`
}

// Dashboard is the wire representation of the Bronto Dashboards API's
// Dashboard schema.
type Dashboard struct {
	Id          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Widgets     []Widget          `json:"widgets"`
	Layout      *DashboardLayout  `json:"layout"`
	Tags        map[string]string `json:"tags"`
}

// CreateDashboardRequest is the body of POST /dashboards. The create
// endpoint ignores widget_layouts, so a layout is set with a follow-up
// PatchDashboardLayoutRequest instead.
type CreateDashboardRequest struct {
	Name string `json:"name"`
}

// PatchDashboardNameRequest is one of the two mutually exclusive bodies
// accepted by PATCH /dashboards/{id}.
type PatchDashboardNameRequest struct {
	Name string `json:"name"`
}

// PatchDashboardLayoutRequest is the other body accepted by
// PATCH /dashboards/{id}; it cannot be combined with a name change in the
// same request. WidgetLayouts must be non-nil (an empty slice clears the
// layout): the API rejects a layout whose widget_layouts is missing or null.
type PatchDashboardLayoutRequest struct {
	Layout DashboardLayout `json:"layout"`
}

// AppendDashboardWidgetsRequest is the body of
// POST /dashboards/{id}/widgets.
type AppendDashboardWidgetsRequest struct {
	WidgetIds []string `json:"widget_ids"`
}

// DashboardsList is the response body of GET /dashboards.
type DashboardsList struct {
	Dashboards []Dashboard `json:"dashboards"`
}

// DecodeDashboard decodes a single Dashboard from a JSON response body.
func DecodeDashboard(body string) (Dashboard, error) {
	var d Dashboard
	err := json.NewDecoder(strings.NewReader(body)).Decode(&d)
	return d, err
}

// DecodeDashboardsList decodes a {"dashboards": [...]} response body.
func DecodeDashboardsList(body string) (DashboardsList, error) {
	var list DashboardsList
	err := json.NewDecoder(strings.NewReader(body)).Decode(&list)
	return list, err
}
