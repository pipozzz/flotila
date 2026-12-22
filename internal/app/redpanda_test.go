package app

import (
	"strings"
	"testing"
)

func TestRedpandaKind(t *testing.T) {
	d := &Database{ID: "shop--prod--events", Project: "shop", Environment: "prod", Name: "events", Kind: "redpanda"}
	d.Defaults()
	if d.Version != "v26.2.8" || d.MemoryMB != 1024 || d.Image() != "redpandadata/redpanda:v26.2.8" {
		t.Fatalf("defaults %+v", d)
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if k := Kinds["redpanda"]; !k.Service || !k.NoBackup {
		t.Fatalf("kind %+v", k)
	}
	d.MemoryMB = 256
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "at least 512") {
		t.Fatalf("small memory: %v", err)
	}
	d.MemoryMB = 1024
	d.Backup = &DBBackup{Schedule: "0 3 * * *"}
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "backup: not available for redpanda") {
		t.Fatalf("backup: %v", err)
	}
	if VolumeUID("redpanda") != 101 || VolumeUID("postgres") != 0 {
		t.Fatal("volume uid")
	}

	for env, want := range map[string]string{
		"KAFKA_BROKERS":           "KAFKA_USERNAME KAFKA_PASSWORD KAFKA_SASL_MECHANISM",
		"KAFKA_BOOTSTRAP_SERVERS": "KAFKA_USERNAME KAFKA_PASSWORD KAFKA_SASL_MECHANISM",
		"EVENTS_URL":              "EVENTS_USERNAME EVENTS_PASSWORD EVENTS_SASL_MECHANISM",
	} {
		var got []string
		for _, c := range (DBLink{Env: env, Kind: "redpanda"}).Companions() {
			got = append(got, c[0])
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %v", env, got)
		}
	}
}
