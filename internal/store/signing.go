package store

import "github.com/hashicorp/nomad/api"

// A project's own image signing key (app.SignaturePolicy.SignBuilds): the
// private key in a variable only the control plane reads.
const signingKeyPrefix = "flotila/signing-keys/"

// SigningKey returns the project's private key (PEM, "" if none).
func (s *Store) SigningKey(project string) (string, error) {
	v, _, err := s.c.Variables().Peek(signingKeyPrefix+project, nil)
	if err != nil || v == nil {
		return "", err
	}
	return v.Items["key"], nil
}

// EnsureSigningKey returns the project's private key, storing gen's when
// it has none (one key even when replicas race).
func (s *Store) EnsureSigningKey(project string, gen func() (string, error)) (string, error) {
	for range 3 {
		if k, err := s.SigningKey(project); err != nil || k != "" {
			return k, err
		}
		k, err := gen()
		if err != nil {
			return "", err
		}
		err = s.checkedPut(&api.Variable{Path: signingKeyPrefix + project, Items: api.VariableItems{"key": k}})
		if err == nil {
			return k, nil
		}
	}
	return s.SigningKey(project)
}

// DeleteSigningKey removes the project's key.
func (s *Store) DeleteSigningKey(project string) error {
	_, err := s.c.Variables().Delete(signingKeyPrefix+project, nil)
	return err
}
