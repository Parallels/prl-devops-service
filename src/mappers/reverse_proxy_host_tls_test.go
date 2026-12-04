package mappers

import (
	"encoding/json"
	"testing"

	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/stretchr/testify/assert"
)

const tlsCanary = "-----BEGIN PRIVATE KEY-----canary-----END PRIVATE KEY-----"

func TestReverseProxyTlsKeyIsNeverReturned(t *testing.T) {
	host := data_models.ReverseProxyHost{ID: "h", Host: "x", Port: "1", Tls: &data_models.ReverseProxyHostTls{Enabled: true, Cert: "PUBLIC-CERT", Key: tlsCanary}}

	for name, out := range map[string]interface{}{
		"one":  DtoReverseProxyHostToApi(host),
		"many": DtoReverseProxyHostsToApi([]data_models.ReverseProxyHost{host}),
	} {
		raw, err := json.Marshal(out)
		assert.NoError(t, err)
		assert.NotContains(t, string(raw), "canary", name)
		assert.Contains(t, string(raw), MaskedTlsKey, name)
		assert.Contains(t, string(raw), "PUBLIC-CERT", name+": the certificate is public and stays readable")
	}

	// the stored value is untouched by mapping
	assert.Equal(t, tlsCanary, host.Tls.Key)
}

func TestReverseProxyTlsWithoutKeyStaysWithoutKey(t *testing.T) {
	r := DtoReverseProxyHostTlsToApi(data_models.ReverseProxyHostTls{Enabled: true, Cert: "c"})
	assert.Empty(t, r.Key, "no key stored: nothing to mask")
}
