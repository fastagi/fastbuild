package domain

// Theme is the interface color scheme.
type Theme string

// Supported themes.
const (
	ThemeSystem Theme = "system"
	ThemeLight  Theme = "light"
	ThemeDark   Theme = "dark"
)

// Settings is the finite, code-owned set of preferences.
type Settings struct {
	Theme Theme
	// KeepRunning leaves the app in the tray when its window is closed.
	KeepRunning bool
}

// DefaultSettings applies until the user changes something.
func DefaultSettings() Settings { return Settings{Theme: ThemeSystem, KeepRunning: true} }

// ErrInvalidTheme rejects a theme outside the catalog.
var ErrInvalidTheme = &Error{Code: "SETTING.INVALID_THEME", Message: "Unknown theme."}

// Validate reports whether every value is in its catalog.
func (s Settings) Validate() error {
	switch s.Theme {
	case ThemeSystem, ThemeLight, ThemeDark:
		return nil
	}
	return ErrInvalidTheme
}
