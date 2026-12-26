package flint

// Built-in icon names guaranteed to exist in Flint's React and Vue clients.
const (
	IconBell     = "bell"
	IconStar     = "star"
	IconMore     = "more"
	IconMenu     = "menu"
	IconSidebar  = "sidebar"
	IconExpand   = "expand"
	IconCollapse = "collapse"
	IconClose    = "close"
	IconSearch   = "search"
	IconLanguage = "language"
	IconMonitor  = "monitor"
	IconSun      = "sun"
	IconMoon     = "moon"
	IconChevron  = "chevron"
	IconDown     = "down"
	IconBack     = "back"
	IconPlus     = "plus"
	IconUpload   = "upload"
	IconDownload = "download"
	IconCheck    = "check"
	IconCircleX  = "circle-x"
	IconFilters  = "filters"
	IconRefresh  = "refresh"
	IconEye      = "eye"
	IconPencil   = "pencil"
	IconTrash    = "trash"
	IconHome     = "home"
	IconGrid     = "grid"
	IconPackage  = "package"
	IconStore    = "store"
	IconDocument = "document"
	IconFolder   = "folder"
	IconWorkflow = "workflow"
	IconQueue    = "queue"
	IconProfile  = "profile"
	IconLock     = "lock"
	IconSettings = "settings"
	IconLogout   = "logout"
	IconMail     = "mail"
	IconKey      = "key"
	IconHeart    = "heart"
	IconShield   = "shield"
)

var builtInIcons = map[string]bool{
	IconBell: true, IconStar: true, IconMore: true, IconMenu: true, IconSidebar: true,
	IconExpand: true, IconCollapse: true, IconClose: true, IconSearch: true, IconLanguage: true,
	IconMonitor: true, IconSun: true, IconMoon: true, IconChevron: true, IconDown: true,
	IconBack: true, IconPlus: true, IconUpload: true, IconDownload: true, IconCheck: true,
	IconCircleX: true, IconFilters: true, IconRefresh: true, IconEye: true, IconPencil: true,
	IconTrash: true, IconHome: true, IconGrid: true, IconPackage: true, IconStore: true,
	IconDocument: true, IconFolder: true, IconWorkflow: true, IconQueue: true, IconProfile: true,
	IconLock: true, IconSettings: true, IconLogout: true, IconMail: true, IconKey: true,
	IconHeart: true, IconShield: true,
}

// IsBuiltInIcon reports whether name is one of Flint's built-in SVG icons.
func IsBuiltInIcon(name string) bool {
	return builtInIcons[name]
}
