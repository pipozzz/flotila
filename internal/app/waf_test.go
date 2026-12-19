package app

import "testing"

func TestWAF(t *testing.T) {
	web := func(w *WAF) Service {
		return Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, WAF: w}
	}
	ok := web(&WAF{Mode: " Block ", Paranoia: 2, Exclude: []int{942100, 920350, 942100}})
	if errs := ok.validateWAF(""); len(errs) > 0 || ok.WAF.Mode != "block" || ok.WAF.ExcludeList() != "920350 942100" || ok.WAF.Level() != 2 {
		t.Fatalf("%v %+v", errs, ok.WAF)
	}
	if (&WAF{Mode: "detect"}).Level() != 1 {
		t.Fatal("default paranoia")
	}
	for name, sv := range map[string]Service{
		"no domain": {Name: "w", Port: 80, WAF: &WAF{Mode: "block"}},
		"worker":    {Name: "w", WAF: &WAF{Mode: "detect"}},
		"mode":      web(&WAF{Mode: "on"}),
		"paranoia":  web(&WAF{Mode: "block", Paranoia: 5}),
		"rule":      web(&WAF{Mode: "block", Exclude: []int{0}}),
	} {
		if errs := sv.validateWAF(""); len(errs) == 0 {
			t.Errorf("%s: no error", name)
		}
	}
}
