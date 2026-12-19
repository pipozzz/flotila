package store

import (
	"fmt"
	"testing"
)

func TestPackSBOM(t *testing.T) {
	sb := &SBOM{Image: "acme/web:1"}
	for i := range 3000 {
		sb.Packages = append(sb.Packages, Package{Name: fmt.Sprintf("pkg-%d", i), Version: "1.0.0",
			PURL: fmt.Sprintf("pkg:npm/pkg-%d@1.0.0", i), Target: "app/package-lock.json", Licenses: []string{"MIT"}})
	}
	enc, err := packSBOM(sb)
	if err != nil {
		t.Fatal(err)
	}
	back, err := unpackSBOM(enc)
	if err != nil || len(back.Packages) != 3000 || back.Packages[2999].PURL != "pkg:npm/pkg-2999@1.0.0" {
		t.Fatalf("%v %+v", err, back)
	}
	t.Logf("3000 packages: %d bytes", len(enc))
}
