package panelweb

// WidgetResourceRoute keeps host admission without registering a route name twice.
func WidgetResourceRoute(route Route) Route {
	route.name, route.Destination, route.Page = "", "", ""
	route.navigation = nil
	return route
}
