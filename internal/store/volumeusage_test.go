package store

import (
	"testing"
	"time"
)

func TestVolumeSizeHistory(t *testing.T) {
	v := &VolumeSize{Name: "x-data"}
	day := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	v.Record(100, day)
	if _, ok := v.GrowthPerDay(); ok {
		t.Fatal("growth from one point")
	}
	v.Record(150, day.Add(time.Hour)) // the same day: replaced
	if len(v.History) != 1 || v.History[0].Bytes != 150 || v.Bytes != 150 {
		t.Fatalf("history %+v", v.History)
	}
	for i := 1; i <= 40; i++ {
		v.Record(150+int64(i)*10, day.AddDate(0, 0, i))
	}
	if len(v.History) != VolumeHistoryDays || v.History[len(v.History)-1].Day != "2027-01-10" {
		t.Fatalf("history %d %+v", len(v.History), v.History[len(v.History)-1])
	}
	if g, ok := v.GrowthPerDay(); !ok || g != 10 {
		t.Fatalf("growth %d %v", g, ok)
	}
	u := &VolumeUsage{Volumes: []*VolumeSize{v, {Name: "y-data"}}}
	if sum, n := u.Bytes(); sum != 550 || n != 1 {
		t.Fatalf("bytes %d %d", sum, n)
	}
}
