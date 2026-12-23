package plugin

// UIMenuItem describes a navigation entry contributed by a plugin.
type UIMenuItem struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	LabelEn      string `json:"labelEn,omitempty"`
	Icon         string `json:"icon,omitempty"`
	Path         string `json:"path"`
	Group        string `json:"group,omitempty"`
	Order        int    `json:"order"`
	RequiredPerm string `json:"requiredPerm,omitempty"`
}

// UIRouteMeta binds a frontend route path to a shell component ID.
type UIRouteMeta struct {
	Path        string `json:"path"`
	ComponentID string `json:"componentId"`
	Title       string `json:"title"`
	TitleEn     string `json:"titleEn,omitempty"`
}

// UIManifest summarizes all UI contributions from a plugin.
type UIManifest struct {
	PluginID    string        `json:"pluginId"`
	Name        string        `json:"name"`
	Version     string        `json:"version"`
	Description string        `json:"description,omitempty"`
	Menus       []UIMenuItem  `json:"menus,omitempty"`
	Routes      []UIRouteMeta `json:"routes,omitempty"`
	Slots       []string      `json:"slots,omitempty"`
}

// UIProvider is implemented by plugins that contribute console menus or routes.
type UIProvider interface {
	UIManifest() UIManifest
}
