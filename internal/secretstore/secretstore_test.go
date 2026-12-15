package secretstore_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/secretstore"
	"github.com/pipozzz/flotila/internal/secretstore/storetest"
)

func TestStores(t *testing.T) {
	fake := storetest.New()
	hs := httptest.NewServer(fake)
	defer hs.Close()
	ctx := context.Background()
	fake.Set("secret/shop/stripe", map[string]string{"api_key": "sk_live_1", "webhook": "whsec"})
	fake.Set("kv/legacy", map[string]string{"pw": "old"})
	fake.Set("Production/Stripe API", map[string]string{"credential": "op-value"})
	fake.Set("prod:/backend", map[string]string{"DB_PASSWORD": "inf-value"})

	vault := &app.SecretStore{Project: "shop", Name: "vault", Kind: app.SecretVault, Address: hs.URL, Mount: "secret", KVVersion: 2, Token: storetest.VaultToken}
	approle := &app.SecretStore{Project: "shop", Name: "vr", Kind: app.SecretVault, Address: hs.URL + "/", Mount: "kv", KVVersion: 1, RoleID: storetest.RoleID, SecretID: storetest.SecretID}
	op := &app.SecretStore{Project: "shop", Name: "op", Kind: app.SecretOnePassword, Address: hs.URL, Token: storetest.OPToken}
	inf := &app.SecretStore{Project: "shop", Name: "inf", Kind: app.SecretInfisical, Address: hs.URL, InfisicalProject: "p1", InfisicalEnv: "prod",
		ClientID: storetest.ClientID, ClientSecret: storetest.ClientSecret}

	s := secretstore.NewSession()
	for _, c := range []struct {
		st              *app.SecretStore
		path, key, want string
	}{
		{vault, "shop/stripe", "api_key", "sk_live_1"},
		{vault, "shop/stripe", "webhook", "whsec"},
		{approle, "legacy", "pw", "old"},
		{op, "Production/Stripe API", "credential", "op-value"},
		{inf, "/backend", "DB_PASSWORD", "inf-value"},
	} {
		if got, err := s.Get(ctx, c.st, c.path, c.key); err != nil || got != c.want {
			t.Errorf("%s %s#%s = %q %v, want %q", c.st.Name, c.path, c.key, got, err, c.want)
		}
		if err := s.Check(ctx, c.st); err != nil {
			t.Errorf("check %s: %v", c.st.Name, err)
		}
	}
	if fake.Reads != 4 { // the two Vault keys come from one read
		t.Errorf("reads: %d", fake.Reads)
	}
	for _, c := range []struct {
		st        *app.SecretStore
		path, key string
	}{
		{vault, "shop/none", "x"}, {vault, "shop/stripe", "nope"}, {op, "Production/None", "x"}, {inf, "/backend", "NOPE"},
	} {
		if _, err := s.Get(ctx, c.st, c.path, c.key); !errors.Is(err, secretstore.ErrNotFound) {
			t.Errorf("%s %s#%s: %v, want not found", c.st.Name, c.path, c.key, err)
		}
	}
	bad := *vault
	bad.Token = "wrong"
	if err := secretstore.NewSession().Check(ctx, &bad); err == nil {
		t.Error("a wrong token passes the check")
	}
}

func TestRefs(t *testing.T) {
	v := "postgres://u:${{ secret:vault:shop/db#password }}@h/${{secret:op:Production/Stripe API#credential}}"
	refs := app.SecretRefs(v)
	if len(refs) != 2 || refs[0] != (app.SecretRef{Store: "vault", Path: "shop/db", Key: "password"}) || refs[1].Path != "Production/Stripe API" {
		t.Fatalf("refs: %+v", refs)
	}
	out, err := app.ReplaceSecretRefs(v, func(r app.SecretRef) (string, error) { return "<" + r.Key + ">", nil })
	if err != nil || out != "postgres://u:<password>@h/<credential>" {
		t.Fatalf("replace: %q %v", out, err)
	}
	if len(app.EnvRefs(v)) != 0 {
		t.Fatal("secret references read as app references")
	}
}
