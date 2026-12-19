package evaluate

import "context"

// generatingKey marks a context of an evaluation made for a build that
// generates source (Session.Generating): every plugin is told so
// (Context.generating), and declares then, and never otherwise, what
// generates source in place and what only that needs. Every other
// evaluation is as it was.
type generatingKey struct{}

// generatingFor is ctx, marked as of a build that generates where it is.
func generatingFor(ctx context.Context, generating bool) context.Context {
	if !generating {
		return ctx
	}
	return context.WithValue(ctx, generatingKey{}, true)
}

// generatingOf says whether ctx is of a build that generates source.
func generatingOf(ctx context.Context) bool {
	generating, _ := ctx.Value(generatingKey{}).(bool)
	return generating
}
