package user

import (
	"context"
	"strings"

	"github.com/gin-gonic/gin"
)

// maxInspectedUserAgent bounds how much of a caller-supplied header is searched.
const maxInspectedUserAgent = 512

type sessionDeviceKey struct{}

// deviceMarker names what a User-Agent containing any of its substrings came from.
type deviceMarker struct {
	label    string
	contains []string
}

// Order matters: browsers built on Chromium also claim to be Chrome and Safari, and Chrome claims
// to be Safari. ChromeOS, Android, and iOS also claim to be Linux or macOS.
var (
	deviceClients = []deviceMarker{
		{"Electron", []string{"electron/"}},
		{"Edge", []string{"edg/", "edga/", "edgios/"}},
		{"Opera", []string{"opr/", "opera"}},
		{"Samsung Internet", []string{"samsungbrowser/"}},
		{"Firefox", []string{"firefox/", "fxios/"}},
		{"Chrome", []string{"chrome/", "crios/", "chromium/"}},
		{"Safari", []string{"safari/"}},
	}
	devicePlatforms = []deviceMarker{
		{"Android", []string{"android", "okhttp/"}},
		{"iOS", []string{"iphone", "ipad", "ipod"}},
		{"ChromeOS", []string{"cros "}},
		{"Windows", []string{"windows"}},
		{"macOS", []string{"macintosh", "mac os x"}},
		{"Linux", []string{"linux", "x11"}},
	}
)

// ContextWithSessionDevice records what a sign-in request says about its device, so the session it
// creates can be recognized in the account's session list. Only a coarse label is kept.
func ContextWithSessionDevice(ctx context.Context, userAgent string) context.Context {
	label := describeDevice(userAgent)
	if label == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionDeviceKey{}, label)
}

func sessionDeviceContext(c *gin.Context) context.Context {
	return ContextWithSessionDevice(c.Request.Context(), c.Request.UserAgent())
}

func sessionDeviceFromContext(ctx context.Context) *string {
	label, ok := ctx.Value(sessionDeviceKey{}).(string)
	if !ok || label == "" {
		return nil
	}
	return &label
}

// describeDevice reduces a User-Agent to code-owned browser and platform names, such as
// "Firefox · Windows". It drops versions, models, and anything it does not recognize, so neither
// a fingerprint nor caller-chosen text is ever stored.
func describeDevice(userAgent string) string {
	if len(userAgent) > maxInspectedUserAgent {
		userAgent = userAgent[:maxInspectedUserAgent]
	}
	userAgent = strings.ToLower(userAgent)
	parts := make([]string, 0, 2)
	for _, markers := range [][]deviceMarker{deviceClients, devicePlatforms} {
		if label := matchDeviceMarker(markers, userAgent); label != "" {
			parts = append(parts, label)
		}
	}
	return strings.Join(parts, " · ")
}

func matchDeviceMarker(markers []deviceMarker, userAgent string) string {
	for _, marker := range markers {
		for _, substring := range marker.contains {
			if strings.Contains(userAgent, substring) {
				return marker.label
			}
		}
	}
	return ""
}
