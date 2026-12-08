package discovery

import (
	"github.com/mclucy/lucy/server"
)

const (
	productRankFallbackTier  = 5
	productRankFallbackOrder = 1
)

// productRank prefers the observed primary spelling before the catalogued
// product string. Unranked products fall back to the last tier.
func productRank(identity Identity) (int, int) {
	if tier, order, ok := server.PreferenceRank(
		identity.PrimaryRef().Name.String(),
	); ok {
		return tier, order
	}
	if tier, order, ok := server.PreferenceRank(identity.Product().String()); ok {
		return tier, order
	}
	return productRankFallbackTier, productRankFallbackOrder
}
