package app

import (
	"errors"
	"strings"
)

// MaxEntrypoint is how many items a service's, sidecar's or cron entry's
// entrypoint may have.
const MaxEntrypoint = 32

// validEntrypoint checks an entrypoint override: nil keeps the image's,
// otherwise 1-32 items of at most 4 KiB without NUL, the first not empty.
func validEntrypoint(e []string) error {
	if e == nil {
		return nil
	}
	if len(e) == 0 || len(e) > MaxEntrypoint {
		return errors.New("entrypoint: 1 to 32 items (omit it to keep the image's)")
	}
	if e[0] == "" {
		return errors.New("entrypoint: the first item is the program to run")
	}
	for _, s := range e {
		if strings.ContainsRune(s, 0) || len(s) > 4096 {
			return errors.New("invalid entrypoint")
		}
	}
	return nil
}

// BatchEntrypoint is the entrypoint of the app's one-off jobs (release
// command, runs, cron entries without their own): the first service's, as
// they also take its resources. Nil keeps the image's.
func (a *App) BatchEntrypoint() []string {
	if len(a.Services) == 0 {
		return nil
	}
	return a.Services[0].Entrypoint
}
