// Package addons describes the optional header widgets shown next to the
// dashboard title (the Admin panel's Add-ons tab), and the extension
// points future ones plug into.
//
// Adding an add-on:
//  1. a field in config.Addons and a settings column in internal/store
//     (with a migration), so it's saved and backed up;
//  2. an entry in Catalog;
//  3. its slot in the header (web/templates/index.html, .header-addons)
//     and, if it needs live data, a provider interface like
//     WeatherProvider that the server holds.
package addons

import (
	"context"
	"time"
)

// Info describes an add-on for the Admin panel.
type Info struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Available is false for add-ons that are planned but not built yet;
	// the Admin panel shows them as "coming soon".
	Available bool `json:"available"`
}

// Catalog lists the add-ons in the order the Admin panel shows them.
var Catalog = []Info{
	{ID: "clock", Name: "Time & Date", Description: "Display live local time and date next to the dashboard title.", Available: true},
	{ID: "donetick", Name: "Donetick", Description: "Show the top 3 tasks from Donetick above the first group.", Available: true},
	{ID: "linkding", Name: "Linkding search", Description: "Search your Linkding bookmarks from the dashboard's search bar.", Available: true},
	{ID: "weather", Name: "Weather", Description: "Current conditions and temperature next to the clock.", Available: false},
}

// WeatherStatus is what a weather add-on shows in the header.
type WeatherStatus struct {
	// Icon names the condition's icon (e.g. "sun", "cloud", "rain",
	// "snow"); the page maps it to its own artwork.
	Icon string `json:"icon"`
	// Condition is a short description, e.g. "Light snow".
	Condition string `json:"condition"`
	// Temperature is in Unit ("C" or "F").
	Temperature float64 `json:"temperature"`
	Unit        string  `json:"unit"`
	// UpdatedAt is when the reading was taken.
	UpdatedAt time.Time `json:"updated_at"`
}

// WeatherProvider supplies the current weather. None is wired up yet: a
// future weather add-on implements this (caching its readings, since it's
// asked on every page load) and the server shows its result in the
// header's weather slot. Weather should return quickly; the server gives
// it a short deadline and leaves the slot out on any error.
type WeatherProvider interface {
	Weather(ctx context.Context) (WeatherStatus, error)
}
