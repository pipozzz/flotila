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
