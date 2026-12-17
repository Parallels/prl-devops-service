package telemetry

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/models"
)

// Clients that cannot reach Amplitude themselves (it is often blocked on the
// client side) hand the service a telemetry event with a pull request and the
// service sends it for them. The service is therefore a relay into our
// Amplitude project, so nothing the client supplies is trusted:
//
//   - the event name must be one of the known client events, anything else is dropped;
//   - the only client supplied values that are sent are a pseudonymous client id
//     (a random UUID, hashed here) and a short `origin` label;
//   - event and user properties, and raw ids, are discarded.

// EventClientPullManifest is the only event a client can forward. The name is
// kept as it was so existing dashboards keep working.
const EventClientPullManifest TelemetryEvent = "DEVOPS::PULL_MANIFEST"

// maxClientEventBytes bounds the encoded payload we are willing to decode.
const maxClientEventBytes = 8 * 1024

var (
	// clientEventNames maps the accepted client supplied names to the event
	// that is sent. The single colon spelling is the one the PDFile path used
	// to send by mistake.
	clientEventNames = map[string]TelemetryEvent{
		"":                      EventClientPullManifest,
		"DEVOPS::PULL_MANIFEST": EventClientPullManifest,
		"DEVOPS:PULL_MANIFEST":  EventClientPullManifest,
	}

	// A client id must be a random UUID. It is hashed without a secret so the
	// same client has the same id on every service, which only stays
	// non-reversible while the input has enough entropy; an email address or
	// a username would be guessable, so anything that is not a UUID is refused.
	clientIdPattern     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	clientOriginPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
)

const (
	clientUserHashDomain   = "pd-client"
	clientDeviceHashDomain = "pd-client-device"

	clientIdentityClient  = "client"
	clientIdentityService = "service"
)

// hashClientId returns the hash of a client supplied id, or false when the id
// is not a UUID.
func hashClientId(domain, id string) (string, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !clientIdPattern.MatchString(id) {
		return "", false
	}
	return sha256Hex(domain + ":" + id), true
}

// NewClientEventItem decodes the base64 event a client sent with a pull and
// turns it into a telemetry item that is safe to send. It returns false when
// telemetry is off, or when there is nothing valid to send. The payload is
// never logged.
func NewClientEventItem(ctx basecontext.ApiContext, encoded string) (TelemetryItem, bool) {
	if encoded == "" || !Get().EnableTelemetry {
		return TelemetryItem{}, false
	}
	return buildClientEventItem(ctx, encoded)
}

func buildClientEventItem(ctx basecontext.ApiContext, encoded string) (TelemetryItem, bool) {
	if encoded == "" || len(encoded) > maxClientEventBytes {
		return TelemetryItem{}, false
	}

	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		ctx.LogWarnf("Ignoring client telemetry event: it is not valid base64")
		return TelemetryItem{}, false
	}

	var event models.AmplitudeEvent
	if err := json.Unmarshal(decoded, &event); err != nil {
		ctx.LogWarnf("Ignoring client telemetry event: it is not valid JSON")
		return TelemetryItem{}, false
	}

	name, ok := clientEventNames[strings.TrimSpace(event.EventType)]
	if !ok {
		ctx.LogWarnf("Ignoring client telemetry event: the event type is not allowed")
		return TelemetryItem{}, false
	}

	// Built like every other event, so it carries the service defaults and the
	// hashed service identity. The client's id replaces the identity below.
	item := NewTelemetryItem(ctx, name, nil, nil)
	item.Properties["service_user_id"] = item.UserID

	identity := clientIdentityService
	if userId, ok := hashClientId(clientUserHashDomain, event.AppId); ok {
		identity = clientIdentityClient
		item.UserID = userId
		item.Properties["user_id"] = userId
		item.DeviceId = userId
		if deviceId, ok := hashClientId(clientDeviceHashDomain, event.DeviceId); ok {
			item.DeviceId = deviceId
		}
	}
	item.Properties["client_identity"] = identity

	if origin := strings.ToLower(strings.TrimSpace(event.Origin)); origin != "" {
		if clientOriginPattern.MatchString(origin) {
			item.Properties["origin"] = origin
		} else {
			item.Properties["origin"] = "other"
		}
	}

	return item, true
}

// TrackClientEvent records whether the operation the client asked for worked
// and sends the event.
func TrackClientEvent(item TelemetryItem, success bool) {
	if success {
		item.Properties["success"] = "true"
	} else {
		item.Properties["success"] = "false"
	}
	TrackEvent(item)
}
