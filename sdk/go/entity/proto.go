package entity

import (
	"fmt"

	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// Proto is an entity's reference as the contract carries it.
func Proto(ref Ref) *typev1.EntityRef {
	return &typev1.EntityRef{Kind: ref.Kind, Namespace: ref.Namespace, Name: ref.Name}
}

// Protos are references as the contract carries them.
func Protos(refs []Ref) []*typev1.EntityRef {
	out := make([]*typev1.EntityRef, 0, len(refs))
	for _, ref := range refs {
		out = append(out, Proto(ref))
	}
	return out
}

// FromProto is a reference the contract carried, as the host names
// an entity. A kind or a namespace the message leaves empty is a
// component, and the default namespace.
func FromProto(ref *typev1.EntityRef) Ref {
	return New(ref.GetKind(), ref.GetNamespace(), ref.GetName())
}

// PatternProto is a pattern as the contract carries it: what it leaves
// out is left empty, for the server to find among the entities it holds.
func PatternProto(p Pattern) *typev1.EntityRef {
	return &typev1.EntityRef{Kind: p.Kind, Namespace: p.Namespace, Name: p.Name}
}

// PatternFromProto is a pattern a request carried: a kind it leaves
// empty is a component, and a namespace it leaves empty stands for any.
// Its parts are checked by Pattern.Validate.
func PatternFromProto(ref *typev1.EntityRef) Pattern {
	kind := ref.GetKind()
	if kind == "" {
		kind = KindComponent
	}
	return Pattern{Kind: lowerASCII(kind), Namespace: lowerASCII(ref.GetNamespace()), Name: lowerASCII(ref.GetName())}
}

// PatternProtos are patterns as the API carries them: what each leaves out is
// left empty, for the server to find among the entities it holds. One
// that is no pattern is refused before anything is asked.
func PatternProtos(patterns []Pattern) ([]*typev1.EntityRef, error) {
	var out []*typev1.EntityRef
	for _, p := range patterns {
		if err := p.Validate(); err != nil {
			return nil, fmt.Errorf("%q names no entity: %w", p, err)
		}
		out = append(out, PatternProto(p))
	}
	return out, nil
}
