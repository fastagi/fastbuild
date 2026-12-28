package feature

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

// TestNotificationStreamAcrossReplicas runs two production assemblies on one PostgreSQL database:
// a change made through one replica reaches a stream open on the other, no other user sees it, and
// signing out through the first ends the stream on the second.
func TestNotificationStreamAcrossReplicas(t *testing.T) {
	cfg := featureConfig(t, func(cfg *config.Config) {
		cfg.Realtime.SessionCheckInterval = time.Second
	}, "notification")
	writer, writerEngine := startReplica(t, cfg)
	_, streamEngine := startReplica(t, cfg)
	server := httptest.NewServer(streamEngine)
	t.Cleanup(server.Close)
	tc := func() *testplatform.TestCase { return testplatform.NewTestCase(t, writerEngine) }

	signUp := func(name string) (uint, string) {
		registered := tc().Post("/v1/register").
			WithJSON(map[string]any{"username": name, "email": name + "@example.com", "password": "password123"}).
			Call().AssertCreated().JSON()
		login := tc().Post("/v1/login").
			WithJSON(map[string]any{"username": name, "password": "password123"}).
			Call().AssertOk().JSON()
		return uint(registered["data"].(map[string]any)["id"].(float64)),
			login["data"].(map[string]any)["access_token"].(string)
	}
	open := func(token string) *bufio.Reader {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		t.Cleanup(cancel)
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/v1/notification-events", http.NoBody)
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := server.Client().Do(request)
		require.NoError(t, err)
		t.Cleanup(func() { _ = response.Body.Close() })
		require.Equal(t, http.StatusOK, response.StatusCode)
		return bufio.NewReader(response.Body)
	}
	next := func(reader *bufio.Reader) string {
		t.Helper()
		var frame []string
		for {
			line, err := reader.ReadString('\n')
			require.NoError(t, err)
			switch line = strings.TrimSpace(line); {
			case strings.HasPrefix(line, ":"):
			case line != "":
				frame = append(frame, line)
			case len(frame) > 0:
				return strings.Join(frame, "\n")
			}
		}
	}
	publish := func(userID uint, key string) {
		_, err := writer.NotificationPublisher.Publish(context.Background(), domain.NotificationPublication{
			UserID: userID, IdempotencyKey: key, Kind: "test.created", Title: "Private title", Body: "Private body",
			Channels: []domain.NotificationChannel{domain.NotificationChannelInApp},
		})
		require.NoError(t, err)
	}

	aliceID, aliceToken := signUp("streamalice")
	bobID, bobToken := signUp("streambob")
	alice, bob := open(aliceToken), open(bobToken)
	assert.Equal(t, "event: snapshot\ndata: {\"unread_count\":0}", next(alice))
	assert.Equal(t, "event: snapshot\ndata: {\"unread_count\":0}", next(bob))

	publish(bobID, "bob:1")
	publish(aliceID, "alice:1")
	assert.Equal(t, "event: changed\ndata: {\"type\":\"created\",\"notification_id\":1}", next(bob))
	assert.Equal(t, "event: changed\ndata: {\"type\":\"created\",\"notification_id\":2}", next(alice),
		"the first change Alice sees is her own, although Bob's was committed first")
	tc().Put("/v1/notification-read-state").WithToken(aliceToken).
		WithJSON(map[string]any{"through_id": 2}).Call().AssertOk()
	assert.Equal(t, "event: changed\ndata: {\"type\":\"read_through\",\"notification_id\":2}", next(alice))
	assert.Equal(t, "event: snapshot\ndata: {\"unread_count\":1}", next(open(bobToken)))

	tc().Post("/v1/logout").WithToken(aliceToken).Call()
	ended := next(alice)
	assert.Contains(t, ended, "event: error")
	assert.Contains(t, ended, `"error_code":"AUTH.UNAUTHORIZED"`)
	publish(bobID, "bob:2")
	assert.Contains(t, next(bob), `"type":"created"`, "another session is unaffected")
}
