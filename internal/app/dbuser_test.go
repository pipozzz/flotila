package app

import "testing"

func TestValidateManualDBUser(t *testing.T) {
	ok := []struct {
		kind, name string
		u          ManualDBUser
	}{
		{"postgres", "metabase", ManualDBUser{Role: "readonly"}},
		{"postgres", "etl_1", ManualDBUser{Role: "readwrite", Schema: "reporting"}},
		{"postgres", "migrator", ManualDBUser{Role: "owner", Schema: "public"}},
		{"mysql", "bi", ManualDBUser{Role: "readonly"}},
		{"mariadb", "u_x", ManualDBUser{Role: "owner"}},
	}
	for _, c := range ok {
		if err := ValidateManualDBUser(c.kind, c.name, c.u); err != nil {
			t.Errorf("%s %s: %v", c.kind, c.name, err)
		}
	}
	bad := []struct {
		kind, name string
		u          ManualDBUser
	}{
		{"redis", "bi", ManualDBUser{Role: "readonly"}},
		{"postgres", "Bi", ManualDBUser{Role: "readonly"}},
		{"postgres", "1bi", ManualDBUser{Role: "readonly"}},
		{"postgres", "bi-x", ManualDBUser{Role: "readonly"}},
		{"postgres", "a234567890123456789012345678901x", ManualDBUser{Role: "readonly"}},
		{"postgres", DBUser, ManualDBUser{Role: "readonly"}},
		{"postgres", "postgres", ManualDBUser{Role: "readonly"}},
		{"postgres", "flotila_console", ManualDBUser{Role: "readonly"}},
		{"postgres", "tmp_ana_abcdef", ManualDBUser{Role: "readonly"}},
		{"postgres", "pg_monitor", ManualDBUser{Role: "readonly"}},
		{"postgres", LinkUser("p--e--api"), ManualDBUser{Role: "readonly"}},
		{"postgres", "bi", ManualDBUser{Role: "admin"}},
		{"postgres", "bi", ManualDBUser{Role: ""}},
		{"mysql", "bi", ManualDBUser{Role: "readonly", Schema: "x"}},
		{"postgres", "bi", ManualDBUser{Role: "readonly", Schema: "pg_catalog"}},
		{"postgres", "bi", ManualDBUser{Role: "readonly", Schema: "a;b"}},
		{"postgres", "bi", ManualDBUser{Role: "owner", Schema: "reporting"}},
	}
	for _, c := range bad {
		if err := ValidateManualDBUser(c.kind, c.name, c.u); err == nil {
			t.Errorf("%s %q %+v accepted", c.kind, c.name, c.u)
		}
	}
	if ManualDBUserOf(ManualDBUserKey("bi")) != "bi" || ManualDBUserOf("bi") != "" || ManualDBUserOf(LinkUser("a")) != "" {
		t.Error("ManualDBUserOf")
	}
}
