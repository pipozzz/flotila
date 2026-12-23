package server

// SAML 2.0 sign-in (SP-initiated, HTTP-Redirect to the identity provider,
// HTTP-POST back). Signatures, audience, recipient and validity are checked
// by gosaml2 (goxmldsig); InResponseTo is checked here against the request
// this browser started.
//
// The IdP posts the response cross-site, and a SameSite=Lax cookie does not
// come with a cross-site POST. So the POST (the ACS) only validates the
// response and hands the identity, signed and short-lived, to a GET of the
// callback; that top-level GET carries the state cookie, which must name
// the request the response answers. Without that step anyone could post
// their own valid response into someone else's browser (login CSRF).

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	saml2 "github.com/russellhaering/gosaml2"
	"github.com/russellhaering/gosaml2/types"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/pipozzz/flotila/internal/store"
)

const samlHandoffTTL = 2 * time.Minute

// samlIdP is what flotila needs from the identity provider's metadata.
type samlIdP struct {
	EntityID string
	SSOURL   string // HTTP-Redirect binding
	Certs    []*x509.Certificate
}

func parseIdPMetadata(md string) (*samlIdP, error) {
	if strings.TrimSpace(md) == "" {
		return nil, errors.New("the identity provider's metadata (XML or metadata_url) is required")
	}
	var ed types.EntityDescriptor
	if err := xml.Unmarshal([]byte(md), &ed); err != nil {
		return nil, fmt.Errorf("not SAML metadata: %w", err)
	}
	if ed.IDPSSODescriptor == nil {
		return nil, errors.New("no IDPSSODescriptor: is this the identity provider's metadata?")
	}
	idp := &samlIdP{EntityID: ed.EntityID}
	for _, s := range ed.IDPSSODescriptor.SingleSignOnServices {
		if s.Binding == saml2.BindingHttpRedirect {
			idp.SSOURL = s.Location
		}
	}
	if idp.SSOURL == "" {
		return nil, errors.New("no SingleSignOnService with the HTTP-Redirect binding")
	}
	for _, kd := range ed.IDPSSODescriptor.KeyDescriptors {
		if kd.Use != "" && kd.Use != "signing" {
			continue
		}
		for _, c := range kd.KeyInfo.X509Data.X509Certificates {
			der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(c.Data), ""))
			if err != nil {
				return nil, fmt.Errorf("signing certificate: %w", err)
			}
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				return nil, fmt.Errorf("signing certificate: %w", err)
			}
			idp.Certs = append(idp.Certs, cert)
		}
	}
	if len(idp.Certs) == 0 {
		return nil, errors.New("no signing certificate")
	}
	if idp.EntityID == "" {
		return nil, errors.New("no entityID")
	}
	return idp, nil
}

// fetchMetadata downloads metadata from the identity provider (https, or
// http on loopback for tests).
func fetchMetadata(ctx context.Context, u string) (string, error) {
	pu, err := url.Parse(u)
	if err != nil || pu.Host == "" || (pu.Scheme != "https" && !(pu.Scheme == "http" && isLoopback(pu.Hostname()))) {
		return "", errors.New("an https URL of the identity provider's metadata")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	resp, err := ssoHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("%s answered %s", pu.Host, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(b), err
}

func samlEntityID(r *http.Request, provider string) string {
	return publicBase(r) + "/api/sso/" + provider + "/metadata"
}

func samlSP(r *http.Request, p *store.SSOProvider) (*saml2.SAMLServiceProvider, error) {
	idp, err := parseIdPMetadata(p.Metadata)
	if err != nil {
		return nil, err
	}
	return &saml2.SAMLServiceProvider{
		IdentityProviderSSOURL:      idp.SSOURL,
		IdentityProviderSSOBinding:  saml2.BindingHttpRedirect,
		IdentityProviderIssuer:      idp.EntityID,
		AssertionConsumerServiceURL: callbackURL(r, p.Name),
		ServiceProviderIssuer:       samlEntityID(r, p.Name),
		AudienceURI:                 samlEntityID(r, p.Name),
		IDPCertificateStore:         &dsig.MemoryX509CertificateStore{Roots: idp.Certs},
		NameIdFormat:                "urn:oasis:names:tc:SAML:1.1:nameid-format:unspecified",
		AllowMissingAttributes:      true,
		Clock:                       dsig.NewRealClock(),
	}, nil
}

// samlLogin sends the browser to the identity provider with an
// AuthnRequest; the state cookie remembers its ID.
func (s *Server) samlLogin(w http.ResponseWriter, r *http.Request, p *store.SSOProvider, key []byte, invite, invUser string) {
	sp, err := samlSP(r, p)
	if err != nil {
		slog.Warn("saml", "provider", p.Name, "err", err)
		ssoFail(w, r, "the sign-in provider is misconfigured")
		return
	}
	doc, err := sp.BuildAuthRequestDocument()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	st := ssoState{Provider: p.Name, State: doc.Root().SelectAttrValue("ID", ""), Expires: time.Now().Add(ssoTTL).Unix(), Invite: invite, User: invUser}
	u, err := sp.BuildAuthURLRedirect("", doc)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: ssoCookie, Value: signBlob(key, "flotila-sso-v1", st), Path: "/api/sso/",
		MaxAge: int(ssoTTL.Seconds()), HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, u, http.StatusFound)
}

// samlHandoff carries a validated response from the ACS POST to the GET.
type samlHandoff struct {
	Provider     string   `json:"p"`
	InResponseTo string   `json:"r"`
	Subject      string   `json:"s"`
	Key          string   `json:"k"`
	Name         string   `json:"n"`
	Emails       []string `json:"m"`
	Groups       []string `json:"g"`
	Expires      int64    `json:"e"`
}

// samlACS: POST /api/sso/{name}/callback (SAMLResponse).
func (s *Server) samlACS(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetSSO(r.PathValue("name"))
	if err != nil || p.Kind != "saml" {
		ssoFail(w, r, "unknown sign-in provider")
		return
	}
	ip := s.clientIP(r)
	if s.logins.blocked("ip:"+ip, loginMaxIP) {
		ssoFail(w, r, "too many failed sign-ins; try again in a few minutes")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	id, irt, err := samlValidate(r, p, r.PostFormValue("SAMLResponse"))
	if errors.Is(err, errIdPInitiated) {
		ssoFail(w, r, "start the sign-in from flotila (identity provider initiated sign-in is not supported)")
		return
	}
	if err != nil {
		s.logins.failed("ip:" + ip)
		slog.Warn("saml failed", "provider", p.Name, "ip", ip, "err", err)
		ssoFail(w, r, "sign-in failed: the identity provider's answer was not accepted")
		return
	}
	key, err := s.sessionKey()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	h := samlHandoff{Provider: p.Name, InResponseTo: irt, Subject: id.Subject, Key: id.Key, Name: id.Name,
		Emails: id.Emails, Groups: id.Groups, Expires: time.Now().Add(samlHandoffTTL).Unix()}
	http.Redirect(w, r, callbackURL(r, p.Name)+"?saml="+url.QueryEscape(signBlob(key, "flotila-saml-v1", h)), http.StatusSeeOther)
}

var errIdPInitiated = errors.New("no InResponseTo: identity provider initiated")

// samlValidate checks a SAMLResponse (signature by the IdP's certificate,
// issuer, recipient, audience, validity) and returns who signed in and the
// request it answers.
func samlValidate(r *http.Request, p *store.SSOProvider, encoded string) (*ssoIdentity, string, error) {
	sp, err := samlSP(r, p)
	if err != nil {
		return nil, "", err
	}
	info, err := sp.RetrieveAssertionInfo(encoded)
	if err != nil {
		return nil, "", err
	}
	a := info.Assertions[0]
	if info.WarningInfo == nil || info.WarningInfo.NotInAudience || info.WarningInfo.InvalidTime ||
		a.Conditions == nil || len(a.Conditions.AudienceRestrictions) == 0 {
		return nil, "", errors.New("the assertion is not for this service or not valid now")
	}
	irt := ""
	if a.Subject != nil && a.Subject.SubjectConfirmation != nil && a.Subject.SubjectConfirmation.SubjectConfirmationData != nil {
		irt = a.Subject.SubjectConfirmation.SubjectConfirmationData.InResponseTo
	}
	if irt == "" {
		return nil, "", errIdPInitiated
	}
	return samlIdentity(p, info), irt, nil
}

// samlFinish: GET /api/sso/{name}/callback?saml=… with the state cookie.
func (s *Server) samlFinish(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) {
	key, err := s.sessionKey()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var h samlHandoff
	var st ssoState
	c, cerr := r.Cookie(ssoCookie)
	now := time.Now().Unix()
	if verifyBlob(key, "flotila-saml-v1", r.URL.Query().Get("saml"), &h) != nil || h.Provider != p.Name || now > h.Expires ||
		cerr != nil || verifyBlob(key, "flotila-sso-v1", c.Value, &st) != nil || st.Provider != p.Name || now > st.Expires ||
		st.State == "" || st.State != h.InResponseTo {
		ssoFail(w, r, "the sign-in expired or was started in another browser; try again")
		return
	}
	s.finishSSO(w, r, p, &ssoIdentity{Subject: h.Subject, Key: h.Key, Name: h.Name, Emails: h.Emails, Groups: h.Groups}, st)
}

// Attribute names tried when the provider names none (Okta/Keycloak
// style, Entra ID/ADFS claims, LDAP OIDs).
var (
	samlEmailAttrs  = []string{"email", "mail", "emailaddress", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress", "urn:oid:0.9.2342.19200300.100.1.3"}
	samlNameAttrs   = []string{"name", "displayname", "username", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name", "urn:oid:2.16.840.1.113730.3.1.241"}
	samlGroupsAttrs = []string{"groups", "group", "memberof", "role", "http://schemas.microsoft.com/ws/2008/06/identity/claims/groups"}
)

// samlAttr returns the values of the first attribute found by name or
// friendly name (case-insensitive).
func samlAttr(info *saml2.AssertionInfo, names ...string) []string {
	for _, n := range names {
		if n == "" {
			continue
		}
		for _, a := range info.Values {
			if strings.EqualFold(a.Name, n) || strings.EqualFold(a.FriendlyName, n) {
				var out []string
				for _, v := range a.Values {
					if t := strings.TrimSpace(v.Value); t != "" {
						out = append(out, t)
					}
				}
				if len(out) > 0 {
					return out
				}
			}
		}
	}
	return nil
}

func samlIdentity(p *store.SSOProvider, info *saml2.AssertionInfo) *ssoIdentity {
	first := func(v []string) string {
		if len(v) > 0 {
			return v[0]
		}
		return ""
	}
	pick := func(own string, defaults []string) []string {
		if own != "" {
			return samlAttr(info, own)
		}
		return samlAttr(info, defaults...)
	}
	email := strings.ToLower(first(pick(p.EmailAttr, samlEmailAttrs)))
	if email == "" && strings.Contains(info.NameID, "@") {
		email = strings.ToLower(info.NameID)
	}
	id := &ssoIdentity{Subject: info.NameID, Key: email, Name: first(pick(p.NameAttr, samlNameAttrs)), Groups: pick(p.GroupsAttr, samlGroupsAttrs)}
	if email != "" {
		id.Emails = []string{email}
	} else {
		id.Key = strings.ToLower(info.NameID)
	}
	if id.Name == "" {
		id.Name = id.Key
	}
	slices.Sort(id.Groups)
	return id
}

// samlMetadata: GET /api/sso/{name}/metadata, the service provider's
// metadata for the identity provider (its URL is also the entity ID).
func (s *Server) samlMetadata(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetSSO(r.PathValue("name"))
	if err != nil || p.Kind != "saml" {
		http.NotFound(w, r)
		return
	}
	ed := types.EntityDescriptor{
		EntityID: samlEntityID(r, p.Name),
		SPSSODescriptor: &types.SPSSODescriptor{
			WantAssertionsSigned:       true,
			ProtocolSupportEnumeration: "urn:oasis:names:tc:SAML:2.0:protocol",
			NameIDFormats:              []string{"urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress", "urn:oasis:names:tc:SAML:2.0:nameid-format:persistent"},
			AssertionConsumerServices:  []types.IndexedEndpoint{{Binding: saml2.BindingHttpPost, Location: callbackURL(r, p.Name), Index: 1}},
		},
	}
	b, err := xml.MarshalIndent(ed, "", "  ")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	w.Write([]byte(xml.Header))
	w.Write(b)
}
