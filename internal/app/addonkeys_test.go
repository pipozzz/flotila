package app

import (
	"encoding/json"
	"strings"
	"testing"
)

// Records stored before the rename to add-ons (#902) read with their old
// keys and write the new ones.
func TestOldAddonKeys(t *testing.T) {
	var a App
	if err := json.Unmarshal([]byte(`{"id":"p--e--web","name":"web","databases":[{"db":"p--e--pg","env":"DATABASE_URL"}],"services":[]}`), &a); err != nil {
		t.Fatal(err)
	}
	if len(a.Databases) != 1 || a.Databases[0].DB != "p--e--pg" || a.Databases[0].Env != "DATABASE_URL" {
		t.Fatalf("old links: %+v", a.Databases)
	}
	b, _ := json.Marshal(a)
	if s := string(b); !strings.Contains(s, `"addons":[{"addon":"p--e--pg"`) || strings.Contains(s, `"databases"`) || strings.Contains(s, `"db"`) {
		t.Errorf("written: %s", s)
	}
	var back App
	json.Unmarshal(b, &back)
	if len(back.Databases) != 1 || back.Databases[0].DB != "p--e--pg" {
		t.Errorf("round trip: %+v", back.Databases)
	}
	// The new key wins over the old one.
	json.Unmarshal([]byte(`{"addons":[{"addon":"new"}],"databases":[{"db":"old"}]}`), &a)
	if len(a.Databases) != 1 || a.Databases[0].DB != "new" {
		t.Errorf("new key: %+v", a.Databases)
	}

	var q Quota
	json.Unmarshal([]byte(`{"apps":3,"databases":2}`), &q)
	if q.Databases != 2 || q.Apps != 3 {
		t.Errorf("old quota: %+v", q)
	}
	json.Unmarshal([]byte(`{"addons":0,"databases":2}`), &q)
	if q.Databases != 0 {
		t.Errorf("new quota key: %+v", q)
	}
	if b, _ := json.Marshal(Quota{Databases: 4}); string(b) != `{"addons":4}` {
		t.Errorf("quota written: %s", b)
	}

	var f ProjectFile
	if err := json.Unmarshal([]byte(`{"project":"p","environments":{"e":{"databases":{"pg":{"kind":"postgres"}},"apps":{"web":{"databases":[{"db":"pg"}]}}}}}`), &f); err != nil {
		t.Fatal(err)
	}
	e := f.Environments["e"]
	if e.Databases["pg"]["kind"] != "postgres" {
		t.Errorf("old file add-ons: %+v", e.Databases)
	}
	links, _ := e.Apps["web"]["addons"].([]any)
	if len(links) != 1 || links[0].(map[string]any)["addon"] != "pg" || e.Apps["web"]["databases"] != nil {
		t.Errorf("old file links: %+v", e.Apps["web"])
	}
}
