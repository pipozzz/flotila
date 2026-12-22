package metrics

import (
	"strings"
	"testing"
)

func TestWriteText(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("x_requests_total", "Requests.\nBy route.", "route", "code")
	c.Inc("GET /a", "200")
	c.Add(2, "GET /a", "200")
	c.Inc(`a"b\c`+"\n", "500")
	c.Add(-1, "GET /a", "200") // ignored
	g := r.Gauge("x_up", "Up.")
	g.Set(1)
	r.Gauge("x_empty", "Never set.", "a") // no series: not written
	r.GaugeFunc("x_func", "From a func.", func() float64 { return 2.5 })
	h := r.Histogram("x_seconds", "Latency.", []float64{1, 0.1}, "route")
	h.Observe(0.05, "r")
	h.Observe(0.1, "r") // on a bound: counted in it
	h.Observe(0.5, "r")
	h.Observe(7, "r")

	var b strings.Builder
	if err := r.WriteText(&b); err != nil {
		t.Fatal(err)
	}
	want := `# HELP x_requests_total Requests.\nBy route.
# TYPE x_requests_total counter
x_requests_total{route="GET /a",code="200"} 3
x_requests_total{route="a\"b\\c\n",code="500"} 1
# HELP x_up Up.
# TYPE x_up gauge
x_up 1
# HELP x_func From a func.
# TYPE x_func gauge
x_func 2.5
# HELP x_seconds Latency.
# TYPE x_seconds histogram
x_seconds_bucket{route="r",le="0.1"} 2
x_seconds_bucket{route="r",le="1"} 3
x_seconds_bucket{route="r",le="+Inf"} 4
x_seconds_sum{route="r"} 7.65
x_seconds_count{route="r"} 4
`
	if got := b.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if v := c.Get("GET /a", "200"); v != 3 {
		t.Fatalf("Get = %v", v)
	}
	n := 0
	h.Each(func(values []string, count uint64, sum float64) {
		n++
		if values[0] != "r" || count != 4 {
			t.Fatalf("Each: %v %d %v", values, count, sum)
		}
	})
	if n != 1 {
		t.Fatalf("Each called %d times", n)
	}
}

func TestEscapeLabel(t *testing.T) {
	for in, want := range map[string]string{
		"plain":  "plain",
		`q"uote`: `q\"uote`,
		`back\`:  `back\\`,
		"nl\nx":  `nl\nx`,
	} {
		if got := EscapeLabel(in); got != want {
			t.Errorf("EscapeLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGaugeDelete(t *testing.T) {
	r := NewRegistry()
	g := r.Gauge("x_depth", "Depth.", "queue")
	g.Set(3, "a")
	g.Set(4, "b")
	g.Delete("a")
	var b strings.Builder
	r.WriteText(&b)
	if strings.Contains(b.String(), `queue="a"`) || !strings.Contains(b.String(), `x_depth{queue="b"} 4`) {
		t.Fatalf("after delete:\n%s", b.String())
	}
}
