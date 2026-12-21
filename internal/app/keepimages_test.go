package app

import (
	"strings"
	"testing"
)

func TestKeepImagesValidate(t *testing.T) {
	for n, ok := range map[int]bool{0: true, 1: true, 20: true, MaxKeepImages: true, -1: false, MaxKeepImages + 1: false} {
		a := &App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web",
			Source:   &GitSource{Repo: "https://github.com/acme/web", KeepImages: n},
			Services: []Service{{Name: "web", Port: 8080, Count: 1}}}
		a.Defaults()
		err := a.Validate()
		if ok != (err == nil) || (err != nil && !strings.Contains(err.Error(), "keep_images")) {
			t.Errorf("keep_images %d: %v", n, err)
		}
	}
}
