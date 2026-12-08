package server

import "io/fs"

func subFS() fs.FS {
	f, err := fs.Sub(uiFS, "ui")
	if err != nil {
		panic(err)
	}
	return f
}
