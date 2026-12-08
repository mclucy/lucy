package retry

import (
	"cmp"
	"context"
	"maps"
	"slices"
)

// SplitPolicy selects whether a failed batch is retried per part.
type SplitPolicy uint8

const (
	// SplitNone reports one batch failure for every key it carried.
	SplitNone SplitPolicy = iota
	// SplitBatches bisects a failed batch while its failure is splittable.
	SplitBatches
)

// Batch resolves keys through a provider's batched lookup.
type Batch[K cmp.Ordered, V any] struct {
	// Size bounds one request.
	Size int
	// Split selects per-part retry of a failed batch.
	Split SplitPolicy
	// Resolve performs one request for batch. Keys it omits are misses.
	// Per-key errors report entries the response made unusable without
	// failing the request; a non-nil error fails the whole batch.
	Resolve func(context.Context, []K) (map[K]V, map[K]error, error)
}

// All resolves keys in bounded batches. Keys are sorted and deduplicated in
// place, so every request body is independent of discovery order and the
// caller owns the slice. With SplitBatches, a failed batch is split in halves
// and retried per part while the failure is splittable and the split budget
// allows, so one transient failure cannot leave every input unresolved. A
// throttle stops the split and every later batch, which reports the same
// error; All returns it so the caller can also stop follow-on requests that
// would reach the provider before its delay passes.
func (b Batch[K, V]) All(
	ctx context.Context,
	keys []K,
) (map[K]V, map[K]error, error) {
	slices.Sort(keys)
	keys = slices.Compact(keys)
	values := make(map[K]V, len(keys))
	errs := make(map[K]error)
	size := max(b.Size, 1)
	var throttle error
	for batch := range slices.Chunk(keys, size) {
		if throttle != nil {
			for _, key := range batch {
				errs[key] = throttle
			}
			continue
		}
		throttle = b.resolve(ctx, batch, 0, values, errs)
	}
	return values, errs, throttle
}

// resolve resolves one batch and merges its outcome. It returns the throttle
// that ended the lookup, if any.
func (b Batch[K, V]) resolve(
	ctx context.Context,
	batch []K,
	depth int,
	values map[K]V,
	errs map[K]error,
) error {
	found, foundErrs, err := b.Resolve(ctx, batch)
	if err == nil {
		maps.Copy(values, found)
		maps.Copy(errs, foundErrs)
		return nil
	}
	if b.Split == SplitBatches &&
		len(batch) > 1 &&
		depth < MaxSplitDepth &&
		ctx.Err() == nil &&
		Splittable(err) {
		middle := len(batch) / 2
		throttle := b.resolve(ctx, batch[:middle], depth+1, values, errs)
		if throttle != nil {
			for _, key := range batch[middle:] {
				errs[key] = throttle
			}
			return throttle
		}
		return b.resolve(ctx, batch[middle:], depth+1, values, errs)
	}
	for _, key := range batch {
		errs[key] = err
	}
	if Throttled(err) {
		return err
	}
	return nil
}
