package yamlx

import "testing"

func TestToJSON(t *testing.T) {
	got, err := ToJSON([]byte("env:\n  Y: \"1\"\n  on: off\n  n: 2\n1: x\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"1":"x","env":{"Y":"1","n":2,"on":"off"}}`; string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestFromJSON(t *testing.T) {
	in := `{"b":["x\u007fy","z\u0085","on","y","1.0",null,true],"a":{"n":12345678901234567890,"i":-3,"f":2.5,"e":""},"Y":"line1\nline2\n"}`
	out, err := FromJSON([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	back, err := ToJSON(out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := `{"Y":"line1\nline2\n","a":{"e":"","f":2.5,"i":-3,"n":12345678901234567890},"b":["x` + "\u007f" + `y","z` + "\u0085" + `","on","y","1.0",null,true]}`; string(back) != want {
		t.Fatalf("got  %s\nwant %s\nyaml:\n%s", back, want, out)
	}
	if _, err := FromJSON([]byte("{")); err == nil {
		t.Fatal("bad JSON converted")
	}
}
