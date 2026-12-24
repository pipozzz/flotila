package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/compose"
)

// convertCompose converts a compose file with the local files it
// references (configs and secrets with file:, env_file) read next to it:
// only inside its directory (os.Root: no .., no symlinks out), regular
// files up to compose.MaxRefBytes. Files it cannot read stay warnings.
func convertCompose(file string, raw []byte, project, env string) (*app.ProjectFile, []string, error) {
	doc, warnings, refs, err := compose.ConvertFiles(raw, project, env, nil)
	if err != nil || len(refs) == 0 {
		return doc, warnings, err
	}
	root, err := os.OpenRoot(filepath.Dir(file))
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	files := map[string][]byte{}
	var problems []string
	for _, r := range refs {
		b, err := readRef(root, r.Path)
		switch {
		case err == nil:
			files[r.Path] = b
		case errors.Is(err, fs.ErrNotExist) && !r.Required:
		case errors.Is(err, fs.ErrNotExist):
			// The conversion warns about it.
		default:
			problems = append(problems, fmt.Sprintf("%s %s: %v", r.Kind, r.Path, err))
		}
	}
	doc, warnings, _, err = compose.ConvertFiles(raw, project, env, files)
	return doc, append(problems, warnings...), err
}

func readRef(root *os.Root, p string) ([]byte, error) {
	f, err := root.Open(filepath.FromSlash(p))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file: not read")
	}
	if st.Size() > compose.MaxRefBytes {
		return nil, fmt.Errorf("over %d KiB: not read", compose.MaxRefBytes>>10)
	}
	return io.ReadAll(io.LimitReader(f, compose.MaxRefBytes+1))
}
