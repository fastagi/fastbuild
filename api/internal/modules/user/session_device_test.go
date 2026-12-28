package user

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDescribeDeviceKeepsOnlyCoarseKnownLabels(t *testing.T) {
	tests := map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36":                   "Chrome · macOS",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36 Edg/142.0.0.0":           "Edge · Windows",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:145.0) Gecko/20100101 Firefox/145.0":                                                        "Firefox · Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Mobile/15E148 Safari/604.1": "Safari · iOS",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/142.0 Mobile/15E148 Safari/604.1":  "Chrome · iOS",
		"Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Mobile Safari/537.36":                  "Chrome · Android",
		"Mozilla/5.0 (X11; CrOS x86_64 16000.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36":                          "Chrome · ChromeOS",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) FastBuild/1.0 Chrome/140.0.0.0 Electron/38.0.0 Safari/537.36":     "Electron · Linux",
		"okhttp/4.12.0":                          "Android",
		"curl/8.7.1":                             "",
		"":                                       "",
		"<script>alert(1)</script>":              "",
		strings.Repeat("x", 600) + " Chrome/1.0": "",
	}
	for userAgent, want := range tests {
		got := describeDevice(userAgent)
		assert.Equal(t, want, got, userAgent)
		assert.LessOrEqual(t, len([]rune(got)), 40, "must fit the column")
	}
	for _, client := range deviceClients {
		for _, platform := range devicePlatforms {
			assert.LessOrEqual(t, len([]rune(client.label+" · "+platform.label)), 40)
		}
	}

	assert.Nil(t, sessionDeviceFromContext(ContextWithSessionDevice(context.Background(), "curl/8.7.1")))
	require.NotNil(t, sessionDeviceFromContext(ContextWithSessionDevice(context.Background(), "okhttp/4.12.0")))
}
