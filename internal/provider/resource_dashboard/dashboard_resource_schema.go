package resource_dashboard

// Hand-written schema and model for the bronto_dashboard resource. Not run
// through the tfplugingen pipeline: widget_ids and widget_layouts need Set
// semantics (order isn't preserved by the API, same reasoning as
// login_methods on the user resource), and reconciling widget membership
// via separate append/remove endpoints doesn't fit the generator's model.
//
// widget_ids and widget_layouts are Optional+Computed with
// UseStateForUnknown. Without it, any change to the dashboard (e.g. a
// rename) plans them as unknown when they're not set in config, and Update
// would read that as "no widgets" / "no layout" and detach every widget or
// send an empty layout, which the API rejects with a 400. Appending or removing widgets doesn't
// touch the stored layout on the API side, so carrying the prior layout
// forward is always consistent with what the API returns afterwards.

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func DashboardResourceSchema(ctx context.Context) schema.Schema {
	return schema.Schema{
		Description:         "Manages a Bronto dashboard.",
		MarkdownDescription: "Manages a Bronto dashboard.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				Description:         "The unique identifier for the dashboard",
				MarkdownDescription: "The unique identifier for the dashboard",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:            true,
				Description:         "The name of the dashboard",
				MarkdownDescription: "The name of the dashboard",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 255),
				},
			},
			"description": schema.StringAttribute{
				Computed:            true,
				Description:         "The description of the dashboard. The API does not currently support setting this on create or update.",
				MarkdownDescription: "The description of the dashboard. The API does not currently support setting this on create or update.",
			},
			"widget_ids": schema.SetAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Description:         "The IDs of the widgets attached to this dashboard",
				MarkdownDescription: "The IDs of the widgets attached to this dashboard",
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
			},
			// A plain set-of-objects attribute rather than a SetNestedAttribute:
			// when a nested attribute is removed from config, Terraform core
			// proposes null instead of the prior value, so the plan shows a
			// no-op update on every run. Plain attributes keep the prior value.
			// The trade-off is that the inner fields can't carry their own
			// validators, so validateWidgetLayouts checks them instead.
			"widget_layouts": schema.SetAttribute{
				ElementType: widgetLayoutObjectType,
				Optional:    true,
				Computed:    true,
				Description: "The position and size of each widget on the dashboard grid, as objects with widget_id, x, y, w and h " +
					"(x and y are the top-left corner, w and h the width and height, all in grid units and at least 0). " +
					"If not set, the layout is left as it is (for example, as arranged in the Bronto UI) and only read back. " +
					"If set, it replaces the whole stored layout, so include an entry for every widget you want positioned. " +
					"Each widget_id must also be in widget_ids.",
				MarkdownDescription: "The position and size of each widget on the dashboard grid, as objects with `widget_id`, `x`, `y`, `w` and `h` " +
					"(`x` and `y` are the top-left corner, `w` and `h` the width and height, all in grid units and at least 0). " +
					"If not set, the layout is left as it is (for example, as arranged in the Bronto UI) and only read back. " +
					"If set, it replaces the whole stored layout, so include an entry for every widget you want positioned. " +
					"Each `widget_id` must also be in `widget_ids`.",
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
			},
			"tags": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Description: "A map of key value pairs associated with the dashboard, not including any inherited from the provider's default_tags - see tags_all for the full set. " +
					"Applied via individual tag API calls, not the dashboard's own create/update endpoints, so each changed key costs a separate request.",
				MarkdownDescription: "A map of key value pairs associated with the dashboard, not including any inherited from the provider's `default_tags` - see `tags_all` for the full set. " +
					"Applied via individual tag API calls, not the dashboard's own create/update endpoints, so each changed key costs a separate request.",
			},
			"tags_all": schema.MapAttribute{
				ElementType:         types.StringType,
				Computed:            true,
				Description:         "The full set of tags on the dashboard, including both tags and any merged in from the provider's default_tags.",
				MarkdownDescription: "The full set of tags on the dashboard, including both `tags` and any merged in from the provider's `default_tags`.",
			},
		},
	}
}

type DashboardModel struct {
	Id            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Description   types.String `tfsdk:"description"`
	WidgetIds     types.Set    `tfsdk:"widget_ids"`
	WidgetLayouts types.Set    `tfsdk:"widget_layouts"`
	Tags          types.Map    `tfsdk:"tags"`
	TagsAll       types.Map    `tfsdk:"tags_all"`
}

type WidgetLayoutModel struct {
	WidgetId types.String  `tfsdk:"widget_id"`
	X        types.Float64 `tfsdk:"x"`
	Y        types.Float64 `tfsdk:"y"`
	W        types.Float64 `tfsdk:"w"`
	H        types.Float64 `tfsdk:"h"`
}

// widgetLayoutObjectType mirrors WidgetLayoutModel's attribute types, for
// building the widget_layouts set from API responses.
var widgetLayoutObjectType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"widget_id": types.StringType,
		"x":         types.Float64Type,
		"y":         types.Float64Type,
		"w":         types.Float64Type,
		"h":         types.Float64Type,
	},
}
