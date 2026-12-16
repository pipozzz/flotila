package server

import (
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/samltest"
	"github.com/pipozzz/flotila/internal/store"
)

func TestSAMLValidate(t *testing.T) {
	idp := samltest.New("https://idp.example")
	p := &store.SSOProvider{Name: "okta", Kind: "saml", Metadata: idp.Metadata()}
	if err := validSSO(p); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://flotila.test/api/sso/okta/login", nil)
	sp, err := samlSP(req, p)
	if err != nil {
		t.Fatal(err)
	}
	redirect, err := sp.BuildAuthURL("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(redirect, "https://idp.example/sso?") {
		t.Fatalf("redirect %s", redirect)
	}
	ar, err := samltest.ParseRequest(redirect)
	if err != nil || ar.ACS != "http://flotila.test/api/sso/okta/callback" || ar.Issuer != "http://flotila.test/api/sso/okta/metadata" {
		t.Fatalf("request %+v %v", ar, err)
	}
	ann := samltest.User{NameID: "00u1", Email: "Ann@Example.com", Name: "Ann Smith", Groups: []string{"ops", "dev"}}
	acs := httptest.NewRequest("POST", "http://flotila.test/api/sso/okta/callback", nil)

	_, resp, err := idp.Respond(redirect, ann, samltest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	id, irt, err := samlValidate(acs, p, resp)
	if err != nil {
		t.Fatal(err)
	}
	if irt != ar.ID || id.Subject != "00u1" || id.Key != "ann@example.com" || id.Name != "Ann Smith" ||
		!slices.Equal(id.Groups, []string{"dev", "ops"}) || !slices.Equal(id.Emails, []string{"ann@example.com"}) {
		t.Fatalf("identity %+v %s", id, irt)
	}

	// Configured attribute names; the NameID as the email.
	p2 := *p
	p2.EmailAttr, p2.GroupsAttr = "mail", "roles"
	_, resp, _ = idp.Respond(redirect, samltest.User{NameID: "bob@example.com"}, samltest.Options{})
	if id, _, err := samlValidate(acs, &p2, resp); err != nil || id.Key != "bob@example.com" || len(id.Groups) != 0 {
		t.Fatalf("nameid email: %+v %v", id, err)
	}

	other := samltest.New("https://evil.example")
	for name, o := range map[string]samltest.Options{
		"unsigned":       {Unsigned: true},
		"other key":      {Signer: other},
		"wrong audience": {Audience: "https://someone.else/metadata"},
		"expired":        {Expired: true},
		"idp-initiated":  {InResponseTo: "-"},
	} {
		_, resp, err := idp.Respond(redirect, ann, o)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = samlValidate(acs, p, resp)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		if name == "idp-initiated" && !errors.Is(err, errIdPInitiated) {
			t.Errorf("idp-initiated: %v", err)
		}
	}
	// A response for another ACS (recipient) is refused.
	elsewhere := httptest.NewRequest("POST", "http://other.test/api/sso/okta/callback", nil)
	_, resp, _ = idp.Respond(redirect, ann, samltest.Options{})
	if _, _, err := samlValidate(elsewhere, p, resp); err == nil {
		t.Error("a response for another ACS was accepted")
	}

	if err := validSSO(&store.SSOProvider{Name: "bad", Kind: "saml", Metadata: "<x/>"}); err == nil {
		t.Error("bad metadata accepted")
	}
}
