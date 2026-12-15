resource "bronto_widget" "errors_by_service" {
  name = "5xx errors by service"
  type = "treemap"
  sources = [
    {
      type = "metric"
      id   = "41521f35-1b06-41f0-9cdc-9a938b5739d1"
    }
  ]
}

resource "bronto_dashboard" "application_performance" {
  name       = "Application Performance Dashboard"
  widget_ids = [bronto_widget.errors_by_service.id]

  # Optional: where each widget sits on the dashboard grid. Leave this out to
  # keep whatever layout the dashboard has (e.g. one arranged in the UI).
  widget_layouts = [
    { widget_id = bronto_widget.errors_by_service.id, x = 0, y = 0, w = 6, h = 4 },
  ]

  # Optional: each key change costs a separate API call (there's no bulk tag
  # endpoint), so this is best set once rather than churned frequently.
  tags = {
    team        = "observability"
    environment = "production"
  }
}
