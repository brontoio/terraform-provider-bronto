package resource_dashboard

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	bronto "terraform-provider-bronto/internal"
)

// fakeDashboardAPI is an in-memory stand-in for the dashboard endpoints the
// resource calls. It validates PATCH bodies the same way the real API
// gateway does (DashboardJsonMapper.buildUpdateDashLayoutRequest), so a
// request the real API would reject with 400 fails here too. Status codes
// match the real API too: PATCH responds 204 with no body.
type fakeDashboardAPI struct {
	t *testing.T

	mu        sync.Mutex
	id        string
	name      string
	widgetIds []string
	layout    []bronto.WidgetLayout
	requests  []string // "METHOD /path", in order
	bodies    []string // request bodies, parallel to requests
}

func newFakeDashboardAPI(t *testing.T, id string) *fakeDashboardAPI {
	return &fakeDashboardAPI{t: t, id: id, layout: []bronto.WidgetLayout{}}
}

func (f *fakeDashboardAPI) start() (*httptest.Server, *bronto.Client) {
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	f.t.Cleanup(srv.Close)
	return srv, &bronto.Client{BaseURL: srv.URL, HTTPClient: srv.Client(), ApiKey: "test-key"}
}

func (f *fakeDashboardAPI) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	raw, _ := io.ReadAll(r.Body)
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	f.bodies = append(f.bodies, string(raw))

	dashPath := "/dashboards/" + f.id
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/dashboards":
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.name, _ = body["name"].(string)
		w.WriteHeader(http.StatusCreated)
		f.writeDashboard(w)

	case r.Method == http.MethodGet && r.URL.Path == dashPath:
		w.WriteHeader(http.StatusOK)
		f.writeDashboard(w)

	case r.Method == http.MethodPatch && r.URL.Path == dashPath:
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
			return
		}
		if n, ok := body["name"]; ok {
			_ = json.Unmarshal(n, &f.name)
		} else if l, ok := body["layout"]; ok {
			var layout struct {
				WidgetLayouts *[]bronto.WidgetLayout `json:"widget_layouts"`
			}
			_ = json.Unmarshal(l, &layout)
			if layout.WidgetLayouts == nil {
				http.Error(w, `{"error":"widget_layouts must be provided in layout"}`, http.StatusBadRequest)
				return
			}
			f.layout = *layout.WidgetLayouts
		}
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodPost && r.URL.Path == dashPath+"/widgets":
		var body bronto.AppendDashboardWidgetsRequest
		_ = json.Unmarshal(raw, &body)
		// Like the real store, appending doesn't touch the layout.
		f.widgetIds = append(f.widgetIds, body.WidgetIds...)
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, dashPath+"/widgets/"):
		removed := strings.TrimPrefix(r.URL.Path, dashPath+"/widgets/")
		kept := f.widgetIds[:0]
		for _, id := range f.widgetIds {
			if id != removed {
				kept = append(kept, id)
			}
		}
		f.widgetIds = kept
		w.WriteHeader(http.StatusNoContent)

	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.Error(w, `{"error":"unexpected"}`, http.StatusNotFound)
	}
}

func (f *fakeDashboardAPI) writeDashboard(w http.ResponseWriter) {
	widgets := make([]map[string]string, 0, len(f.widgetIds))
	for _, id := range f.widgetIds {
		widgets = append(widgets, map[string]string{"id": id})
	}
	json.NewEncoder(w).Encode(map[string]any{
		"id":      f.id,
		"name":    f.name,
		"widgets": widgets,
		"layout":  map[string]any{"widget_layouts": f.layout},
		"tags":    map[string]string{},
	})
}

// patchedLayouts returns the bodies of every layout PATCH, in order.
func (f *fakeDashboardAPI) patchedLayouts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for i, req := range f.requests {
		if strings.HasPrefix(req, http.MethodPatch) && strings.Contains(f.bodies[i], `"layout"`) {
			out = append(out, f.bodies[i])
		}
	}
	return out
}

func (f *fakeDashboardAPI) requestIndex(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, req := range f.requests {
		if strings.HasPrefix(req, prefix) {
			return i
		}
	}
	return -1
}
