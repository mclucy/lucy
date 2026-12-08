package providerapi

import "context"

// Page is one page of a provider list. Done reports that this page ended the
// list.
type Page[T any] struct {
	Items []T
	Done  bool
}

// Pages reads a provider list page by page. read receives the number of
// entries already collected and returns the next page. Reading stops after an
// empty page, a page that reports Done, or ctx ends.
func Pages[T any](
	ctx context.Context,
	read func(context.Context, int) (Page[T], error),
) ([]T, error) {
	var items []T
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := read(ctx, len(items))
		if err != nil {
			return nil, err
		}
		items = append(items, page.Items...)
		if len(page.Items) == 0 || page.Done {
			return items, nil
		}
	}
}
