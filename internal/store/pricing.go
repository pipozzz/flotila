package store

import (
	"encoding/json"
	"fmt"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const pricingPath = "flotila/pricing"

// GetPricing is the cluster's prices for cost estimates (ErrNotFound
// when none are set).
func (s *Store) GetPricing() (*app.Pricing, error) {
	v, _, err := s.c.Variables().Peek(pricingPath, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var p app.Pricing
	if err := json.Unmarshal([]byte(v.Items["pricing"]), &p); err != nil {
		return nil, fmt.Errorf("decode pricing: %w", err)
	}
	return &p, nil
}

// PutPricing stores the prices (nil removes them).
func (s *Store) PutPricing(p *app.Pricing) error {
	if p == nil {
		_, err := s.c.Variables().Delete(pricingPath, nil)
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Update(&api.Variable{Path: pricingPath, Items: api.VariableItems{"pricing": string(b)}}, nil)
	return err
}
