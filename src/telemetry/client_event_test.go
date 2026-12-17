package telemetry

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/stretchr/testify/assert"
)

func encodeClientEvent(t *testing.T, payload map[string]interface{}) string {
	t.Helper()
	b, err := json.Marshal(payload)
	assert.NoError(t, err)
	return base64.StdEncoding.EncodeToString(b)
}

const testClientUUID = "3f2b8c1e-5a47-4d9e-8b6a-0c1d2e3f4a5b"

func TestBuildClientEventItem_DropsEverythingClientSupplied(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	item, ok := buildClientEventItem(ctx, encodeClientEvent(t, map[string]interface{}{
		"event_type": "DEVOPS::PULL_MANIFEST",
		"event_properties": map[string]interface{}{
			"email":   "alice@example.com",
			"vm_name": "acme-payroll",
			"path":    "/Users/alice/secret",
		},
		"user_properties": map[string]interface{}{"name": "Alice"},
		"app_id":          testClientUUID,
		"device_id":       "alice-macbook",
		"origin":          "vscode-extension",
	}))
	assert.True(t, ok)
	assert.Equal(t, "DEVOPS::PULL_MANIFEST", item.Type)

	for k, v := range item.Properties {
		assert.NotEqual(t, "email", k)
		assert.NotEqual(t, "vm_name", k)
		assert.NotEqual(t, "path", k)
		if s, isString := v.(string); isString {
			assert.NotContains(t, s, "alice")
			assert.NotContains(t, s, "acme")
		}
	}
	assert.Empty(t, item.Options)
	assert.Equal(t, "vscode-extension", item.Properties["origin"])
	assert.Equal(t, "client", item.Properties["client_identity"])
}

func TestBuildClientEventItem_HashesClientId(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	build := func(appId string) TelemetryItem {
		item, ok := buildClientEventItem(ctx, encodeClientEvent(t, map[string]interface{}{"app_id": appId}))
		assert.True(t, ok)
		return item
	}

	item := build(testClientUUID)
	assert.NotContains(t, item.UserID, testClientUUID)
	assert.Len(t, item.UserID, 64)
	assert.Equal(t, item.UserID, item.Properties["user_id"])
	assert.Equal(t, item.UserID, item.DeviceId, "device falls back to the client id hash")

	// Same client, same id; case does not matter.
	assert.Equal(t, item.UserID, build(strings.ToUpper(testClientUUID)).UserID)
	// Different client, different id.
	assert.NotEqual(t, item.UserID, build("9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d").UserID)
}

func TestBuildClientEventItem_NonUUIDClientIdFallsBackToService(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	for _, id := range []string{"", "alice@example.com", "alice", "1234", testClientUUID + "x"} {
		item, ok := buildClientEventItem(ctx, encodeClientEvent(t, map[string]interface{}{"app_id": id, "device_id": id}))
		assert.True(t, ok, id)
		assert.Equal(t, "service", item.Properties["client_identity"], id)
		assert.Equal(t, item.Properties["service_user_id"], item.UserID, id)
		assert.NotContains(t, item.UserID, "alice", id)
		assert.NotContains(t, item.DeviceId, "alice", id)
	}
}

func TestBuildClientEventItem_EventNames(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	tests := []struct {
		name      string
		eventType string
		want      string
		allowed   bool
	}{
		{"default", "", "DEVOPS::PULL_MANIFEST", true},
		{"exact", "DEVOPS::PULL_MANIFEST", "DEVOPS::PULL_MANIFEST", true},
		{"legacy single colon", "DEVOPS:PULL_MANIFEST", "DEVOPS::PULL_MANIFEST", true},
		{"service event name", "PD-DEVOPS::HEARTBEAT", "", false},
		{"free text", "alice clicked the button", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			item, ok := buildClientEventItem(ctx, encodeClientEvent(t, map[string]interface{}{"event_type": tc.eventType}))
			assert.Equal(t, tc.allowed, ok)
			if tc.allowed {
				assert.Equal(t, tc.want, item.Type)
			}
		})
	}
}

func TestBuildClientEventItem_Origin(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	tests := map[string]interface{}{
		"vscode-extension":      "vscode-extension",
		"  CLI  ":               "cli",
		"Alice's laptop":        "other",
		"/Users/alice":          "other",
		strings.Repeat("a", 64): "other",
		"":                      nil,
	}
	for in, want := range tests {
		item, ok := buildClientEventItem(ctx, encodeClientEvent(t, map[string]interface{}{"origin": in}))
		assert.True(t, ok)
		got, present := item.Properties["origin"]
		if want == nil {
			assert.False(t, present, in)
		} else {
			assert.Equal(t, want, got, in)
		}
	}
}

func TestBuildClientEventItem_RejectsBadPayloads(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	for name, payload := range map[string]string{
		"empty":      "",
		"not base64": "%%%not-base64%%%",
		"not json":   base64.StdEncoding.EncodeToString([]byte("hello")),
		"too big":    base64.StdEncoding.EncodeToString([]byte(`{"origin":"` + strings.Repeat("a", maxClientEventBytes) + `"}`)),
	} {
		_, ok := buildClientEventItem(ctx, payload)
		assert.False(t, ok, name)
	}
}

func TestTrackClientEvent_SetsSuccess(t *testing.T) {
	item := TelemetryItem{Properties: map[string]interface{}{}}
	TrackClientEvent(item, true)
	assert.Equal(t, "true", item.Properties["success"])
	TrackClientEvent(item, false)
	assert.Equal(t, "false", item.Properties["success"])
}
