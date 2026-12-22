package provider

import (
	"bytes"
	"encoding/pem"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// clientAuthModel: TLS client certificates the edge asks for and verifies
// (docs: Edge, Client certificates).
type clientAuthModel struct {
	Mode types.String `tfsdk:"mode"`
	CA   types.String `tfsdk:"ca"`
}

type apiClientAuth struct {
	Mode string `json:"mode,omitempty"`
	CA   string `json:"ca"`
}

func clientAuthSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "TLS client certificates (mutual TLS) for the service's domains, checked by the edge (docs: Edge, Client certificates). Needs domains; every service on a domain needs the same client_auth. The app gets the verified certificate as X-Client-Cert-Subject, X-Client-Cert-Issuer and X-Client-Cert-Fingerprint.",
		Attributes: map[string]schema.Attribute{
			"mode": schema.StringAttribute{Optional: true,
				Description: "require (default): no connection without a certificate the CAs issued. verify_if_given: a certificate is verified when sent, but requests without one go through without the X-Client-Cert-* headers, so the app must check them."},
			"ca": schema.StringAttribute{Required: true,
				Description: "PEM certificates of the CAs whose client certificates are accepted (1-10 CA certificates, no keys), e.g. file(\"clients-ca.pem\")."},
		}}
}

func clientAuthBody(c *clientAuthModel) map[string]any {
	m := map[string]any{"ca": c.CA.ValueString()}
	if s := c.Mode.ValueString(); s != "" {
		m["mode"] = s
	}
	return m
}

// pemCerts is the set of a PEM text's certificates (DER, sorted).
func pemCerts(s string) [][]byte {
	var out [][]byte
	rest := []byte(s)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type == "CERTIFICATE" && !slices.ContainsFunc(out, func(o []byte) bool { return bytes.Equal(o, b.Bytes) }) {
			out = append(out, b.Bytes)
		}
	}
	slices.SortFunc(out, bytes.Compare)
	return out
}

// clientAuthState keeps the configured PEM when it holds the same
// certificates as the stored one (the API keeps them sorted, once each,
// without text around them) and the configured mode when it is the
// default.
func clientAuthState(a *apiClientAuth, prior *clientAuthModel) *clientAuthModel {
	if a == nil {
		return nil
	}
	if prior == nil {
		prior = &clientAuthModel{Mode: types.StringNull(), CA: types.StringNull()}
	}
	ca := types.StringValue(a.CA)
	if p := prior.CA.ValueString(); p != "" && slices.EqualFunc(pemCerts(p), pemCerts(a.CA), bytes.Equal) {
		ca = prior.CA
	}
	mode := optString(a.Mode, prior.Mode)
	switch {
	case a.Mode == "require" && prior.Mode.IsNull():
		mode = types.StringNull()
	case strings.EqualFold(strings.TrimSpace(prior.Mode.ValueString()), a.Mode):
		mode = prior.Mode
	}
	return &clientAuthModel{Mode: mode, CA: ca}
}
