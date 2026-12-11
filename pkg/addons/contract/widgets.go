// SPDX-License-Identifier: MIT
package contract

import (
	"fmt"
	"regexp"
	"slices"
)

// WidgetsFeatureLevel is the feature level of capabilities.ui.widgets.
const WidgetsFeatureLevel uint64 = 31

// MaxWidgets bounds the Home widgets of one add-on.
const MaxWidgets = 4

// Widget sizes, the size scale of the Home grid.
const (
	WidgetSmall  = "s"
	WidgetMedium = "m"
	WidgetLarge  = "l"
)

// WidgetSizes are the sizes a widget may offer.
var WidgetSizes = []string{WidgetSmall, WidgetMedium, WidgetLarge}

// widgetID is the form of a widget id in home.json, which names a widget of
// an add-on by it.
var widgetID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Widget is a component of the add-on module that a person may add to Home.
// The declaration mounts nothing: the host draws a widget only while the
// person's home.json names it and the add-on is usable by that person.
type Widget struct {
	// ID is unique among the widgets of the add-on.
	ID string `json:"id"`
	// Component is the export name in the components of the module.
	Component string `json:"component"`
	// Title and Description are shown in the layout editor; Title also heads
	// the tile unless the person gave it another one.
	Title       *Localized `json:"title"`
	Description *Localized `json:"description"`
	// Sizes are the sizes of the Home grid the component can draw.
	Sizes []string `json:"sizes"`
	// DefaultSize is one of Sizes.
	DefaultSize string `json:"defaultSize"`
}

// UnmarshalJSON refuses unknown, repeated and differently spelled keys.
func (w *Widget) UnmarshalJSON(b []byte) error {
	if _, err := exactObjectFields(b, DefaultLimits().ManifestBytes, "id", "component", "title", "description", "sizes", "defaultSize"); err != nil {
		return err
	}
	type wire Widget
	var v wire
	if err := strictJSON(b, &v, DefaultLimits().ManifestBytes); err != nil {
		return err
	}
	*w = Widget(v)
	return nil
}

// validateWidgets checks the widget declarations of one UI.
func validateWidgets(widgets []Widget) error {
	if len(widgets) > MaxWidgets {
		return fmt.Errorf("an add-on declares at most %d widgets", MaxWidgets)
	}
	seen := map[string]bool{}
	for _, w := range widgets {
		if !widgetID.MatchString(w.ID) || seen[w.ID] {
			return fmt.Errorf("invalid or duplicate widget id %q", w.ID)
		}
		seen[w.ID] = true
		if !componentName.MatchString(w.Component) {
			return fmt.Errorf("widget %s: invalid component name", w.ID)
		}
		if w.Title == nil || !w.Title.valid(MaxTitleChars) || w.Description == nil || !w.Description.valid(MaxDescriptionChars) {
			return fmt.Errorf("widget %s: a title and a description are required", w.ID)
		}
		sizes := map[string]bool{}
		for _, s := range w.Sizes {
			if !slices.Contains(WidgetSizes, s) || sizes[s] {
				return fmt.Errorf("widget %s: sizes are s, m and l, each once", w.ID)
			}
			sizes[s] = true
		}
		if !sizes[w.DefaultSize] {
			return fmt.Errorf("widget %s: defaultSize must be one of sizes", w.ID)
		}
	}
	return nil
}
