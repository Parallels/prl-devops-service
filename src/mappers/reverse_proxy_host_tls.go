package mappers

import (
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/models"
)

// MaskedTlsKey is what an API response carries in place of a TLS private key. The certificate is public and
// stays readable; the key is write-only, like catalog manager credentials. A client that sends a response back
// as an update keeps the stored key by leaving this value in place (the update handler restores it).
const MaskedTlsKey = "********"

func DtoReverseProxyHostTlsToApi(m data_models.ReverseProxyHostTls) models.ReverseProxyHostTls {
	r := models.ReverseProxyHostTls{
		Enabled: m.Enabled,
		Cert:    m.Cert,
	}
	if m.Key != "" {
		r.Key = MaskedTlsKey
	}

	return r
}

func ApiReverseProxyHostTlsToDto(m models.ReverseProxyHostTls) data_models.ReverseProxyHostTls {
	r := data_models.ReverseProxyHostTls{
		Enabled: m.Enabled,
		Cert:    m.Cert,
		Key:     m.Key,
	}

	return r
}
