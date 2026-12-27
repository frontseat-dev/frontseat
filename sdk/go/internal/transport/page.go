package transport

import (
	"errors"
	"iter"
)

// Collect gathers what a sequence the SDK hands back yields, in order:
// every item of a list, every line of a log. Where it ends with an
// error, it is the items that came before, with the error.
func Collect[T any](seq iter.Seq2[T, error]) ([]T, error) {
	var all []T
	for item, err := range seq {
		if err != nil {
			return all, err
		}
		all = append(all, item)
	}
	return all, nil
}

// Paged hands the items a List call answers one at a time, asking for
// each page as the one before is read through, to the last; where a
// page fails, the error, last. Page is the call: given the token of the
// page to ask for, empty for the first, it answers that page's items and
// the token of the next, empty after the last.
func Paged[T any](page func(token string) ([]T, string, error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var none T
		token := ""
		asked := map[string]bool{}
		for {
			asked[token] = true
			items, next, err := page(token)
			if err != nil {
				yield(none, err)
				return
			}
			for _, item := range items {
				if !yield(item, nil) {
					return
				}
			}
			if next == "" {
				return
			}
			if asked[next] {
				yield(none, errors.New("the server answered a page with its own token, and would be asked for it again and again"))
				return
			}
			token = next
		}
	}
}
