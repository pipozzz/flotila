// Package samltest is a fake SAML 2.0 identity provider for tests: it
// publishes metadata with its signing certificate and answers an
// AuthnRequest (the redirect flotila sends the browser to) with a signed
// Response, as a real IdP would post it to the ACS.
package samltest

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/beevik/etree"
	dsig "github.com/russellhaering/goxmldsig"
)

// IdP is the fake identity provider.
type IdP struct {
	EntityID string
	SSOURL   string
	ks       dsig.X509KeyStore
	n        int
}

// New returns an IdP with a fresh signing key; base is its URL.
func New(base string) *IdP {
	return &IdP{EntityID: base + "/idp", SSOURL: base + "/sso", ks: dsig.RandomKeyStoreForTest()}
}

// Metadata is the IdP's metadata XML.
func (i *IdP) Metadata() string {
	_, cert, _ := i.ks.GetKeyPair()
	return fmt.Sprintf(`<?xml version="1.0"?>
<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="%s">
  <md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
    <md:KeyDescriptor use="signing">
      <ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#"><ds:X509Data><ds:X509Certificate>%s</ds:X509Certificate></ds:X509Data></ds:KeyInfo>
    </md:KeyDescriptor>
    <md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="%s"/>
  </md:IDPSSODescriptor>
</md:EntityDescriptor>`, i.EntityID, base64.StdEncoding.EncodeToString(cert), i.SSOURL)
}

// User is who signs in.
type User struct {
	NameID string
	Email  string
	Name   string
	Groups []string
}

// Options bend the answer for negative tests.
type Options struct {
	Audience     string // instead of the requester's entity ID
	InResponseTo string // instead of the request's ID ("-" = none: IdP-initiated)
	Expired      bool
	Unsigned     bool
	Signer       *IdP // sign with another IdP's key
}

// Request is what the AuthnRequest asked for.
type Request struct{ ID, Issuer, ACS string }

// ParseRequest reads the AuthnRequest of a redirect to the IdP.
func ParseRequest(redirect string) (*Request, error) {
	u, err := url.Parse(redirect)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(u.Query().Get("SAMLRequest"))
	if err != nil {
		return nil, err
	}
	xmlb, err := io.ReadAll(flate.NewReader(bytes.NewReader(raw)))
	if err != nil {
		return nil, err
	}
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(xmlb); err != nil {
		return nil, err
	}
	root := doc.Root()
	if root == nil || root.Tag != "AuthnRequest" {
		return nil, errors.New("not an AuthnRequest")
	}
	req := &Request{ID: root.SelectAttrValue("ID", ""), ACS: root.SelectAttrValue("AssertionConsumerServiceURL", "")}
	if is := root.SelectElement("Issuer"); is != nil {
		req.Issuer = is.Text()
	}
	return req, nil
}

// Respond answers the AuthnRequest in redirect for u: the ACS URL and the
// base64 SAMLResponse to post there.
func (i *IdP) Respond(redirect string, u User, o Options) (acs, response string, err error) {
	req, err := ParseRequest(redirect)
	if err != nil {
		return "", "", err
	}
	i.n++
	now := time.Now().UTC()
	if o.Expired {
		now = now.Add(-time.Hour)
	}
	ts := func(t time.Time) string { return t.Format(time.RFC3339) }
	audience := req.Issuer
	if o.Audience != "" {
		audience = o.Audience
	}
	irt := req.ID
	if o.InResponseTo == "-" {
		irt = ""
	} else if o.InResponseTo != "" {
		irt = o.InResponseTo
	}

	const p, a = "urn:oasis:names:tc:SAML:2.0:protocol", "urn:oasis:names:tc:SAML:2.0:assertion"
	resp := etree.NewElement("samlp:Response")
	resp.CreateAttr("xmlns:samlp", p)
	resp.CreateAttr("xmlns:saml", a)
	resp.CreateAttr("ID", fmt.Sprintf("_resp%d", i.n))
	resp.CreateAttr("Version", "2.0")
	resp.CreateAttr("IssueInstant", ts(now))
	resp.CreateAttr("Destination", req.ACS)
	if irt != "" {
		resp.CreateAttr("InResponseTo", irt)
	}
	resp.CreateElement("saml:Issuer").SetText(i.EntityID)
	resp.CreateElement("samlp:Status").CreateElement("samlp:StatusCode").CreateAttr("Value", "urn:oasis:names:tc:SAML:2.0:status:Success")

	as := etree.NewElement("saml:Assertion")
	as.CreateAttr("xmlns:saml", a)
	as.CreateAttr("ID", fmt.Sprintf("_as%d", i.n))
	as.CreateAttr("Version", "2.0")
	as.CreateAttr("IssueInstant", ts(now))
	as.CreateElement("saml:Issuer").SetText(i.EntityID)
	sub := as.CreateElement("saml:Subject")
	nid := sub.CreateElement("saml:NameID")
	nid.CreateAttr("Format", "urn:oasis:names:tc:SAML:2.0:nameid-format:persistent")
	nid.SetText(u.NameID)
	sc := sub.CreateElement("saml:SubjectConfirmation")
	sc.CreateAttr("Method", "urn:oasis:names:tc:SAML:2.0:cm:bearer")
	scd := sc.CreateElement("saml:SubjectConfirmationData")
	if irt != "" {
		scd.CreateAttr("InResponseTo", irt)
	}
	scd.CreateAttr("NotOnOrAfter", ts(now.Add(5*time.Minute)))
	scd.CreateAttr("Recipient", req.ACS)
	cond := as.CreateElement("saml:Conditions")
	cond.CreateAttr("NotBefore", ts(now.Add(-time.Minute)))
	cond.CreateAttr("NotOnOrAfter", ts(now.Add(5*time.Minute)))
	cond.CreateElement("saml:AudienceRestriction").CreateElement("saml:Audience").SetText(audience)
	an := as.CreateElement("saml:AuthnStatement")
	an.CreateAttr("AuthnInstant", ts(now))
	an.CreateAttr("SessionIndex", fmt.Sprintf("_s%d", i.n))
	an.CreateElement("saml:AuthnContext").CreateElement("saml:AuthnContextClassRef").SetText("urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport")
	attrs := as.CreateElement("saml:AttributeStatement")
	attr := func(name string, vals ...string) {
		el := attrs.CreateElement("saml:Attribute")
		el.CreateAttr("Name", name)
		for _, v := range vals {
			el.CreateElement("saml:AttributeValue").SetText(v)
		}
	}
	if u.Email != "" {
		attr("email", u.Email)
	}
	if u.Name != "" {
		attr("displayName", u.Name)
	}
	if len(u.Groups) > 0 {
		attr("groups", u.Groups...)
	}

	if !o.Unsigned {
		signer := i
		if o.Signer != nil {
			signer = o.Signer
		}
		ctx := dsig.NewDefaultSigningContext(signer.ks)
		// Exclusive C14N, as IdPs use: the assertion is signed alone and
		// then embedded in the Response with its own namespaces.
		ctx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
		if as, err = ctx.SignEnveloped(as); err != nil {
			return "", "", err
		}
	}
	resp.AddChild(as)
	doc := etree.NewDocument()
	doc.SetRoot(resp)
	b, err := doc.WriteToBytes()
	if err != nil {
		return "", "", err
	}
	return req.ACS, base64.StdEncoding.EncodeToString(b), nil
}
