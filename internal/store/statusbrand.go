package store

import (
	"encoding/base64"

	"github.com/hashicorp/nomad/api"
)

// Uploaded status page images, one variable per page and kind (a
// variable holds at most 64 KiB, so they cannot share the page's own):
//
//	flotila/uptime/page-assets/<page>/<kind>   items type, hash, data (base64)
const statusAssetPrefix = "flotila/uptime/page-assets/"

// StatusAsset is an uploaded logo or favicon.
type StatusAsset struct {
	Type string
	Hash string
	Data []byte
}

func (s *Store) PutStatusAsset(page, kind string, a *StatusAsset) error {
	_, _, err := s.c.Variables().Create(&api.Variable{Path: statusAssetPrefix + page + "/" + kind, Items: api.VariableItems{
		"type": a.Type, "hash": a.Hash, "data": base64.StdEncoding.EncodeToString(a.Data)}}, nil)
	return err
}

// GetStatusAsset returns the page's image of kind, or ErrNotFound.
func (s *Store) GetStatusAsset(page, kind string) (*StatusAsset, error) {
	v, _, err := s.c.Variables().Peek(statusAssetPrefix+page+"/"+kind, Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	data, err := base64.StdEncoding.DecodeString(v.Items["data"])
	if err != nil {
		return nil, err
	}
	return &StatusAsset{Type: v.Items["type"], Hash: v.Items["hash"], Data: data}, nil
}

func (s *Store) DeleteStatusAsset(page, kind string) error {
	_, err := s.c.Variables().Delete(statusAssetPrefix+page+"/"+kind, nil)
	return err
}
