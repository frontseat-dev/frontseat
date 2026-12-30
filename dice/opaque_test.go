package dice

import (
	"errors"
	"slices"
	"testing"
)

type opaqueReader bool

func (opaqueReader) Equal(a, b string) bool { return a == b }
func (use opaqueReader) Compute(c *Computations[*settings]) (string, error) {
	c.Input.ran = append(c.Input.ran, consumer)
	base, err := ComputeOpaque(c, config)
	if err != nil || !use {
		return "Aaa", err
	}
	value, err := OpaqueIntoValue(c, base)
	return value[0], err
}

// Buck2 dice_tests/src/opaque.rs, key_does_not_read_opaque, plus a
// control which reads the whole value through the same opaque request.
func TestBuck2UnusedOpaqueValue(t *testing.T) {
	for _, use := range []opaqueReader{false, true} {
		e := NewEngine[*settings]()
		check := func(x, want string, order ...property) {
			t.Helper()
			in := &settings{x: x}
			tx := changedSettings(t, e, in)
			defer tx.Close()
			got, err := Compute(tx, use)
			if err != nil || got != want || !slices.Equal(in.ran, order) {
				t.Fatalf("use=%v got %q, %v, %v want %q, %v", use, got, err, in.ran, want, order)
			}
		}
		check("Aaa", "Aaa", consumer, config)
		if use {
			check("Bbb", "Bbb", config, consumer)
		} else {
			check("Bbb", "Aaa")
		}
	}
}

func TestOpaqueValueCannotCrossReaders(t *testing.T) {
	e := NewEngine[*inputs]()
	a, b := inject(t, e, 1), inject(t, e, 2)
	v, err := ComputeOpaque(a, layer{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpaqueIntoValue(b, v); !errors.Is(err, ErrOpaqueScope) {
		t.Fatalf("foreign handle accepted: %v", err)
	}
	if got, err := OpaqueIntoValue(a, v); got != 1 || err != nil {
		t.Fatalf("owner got %d, %v", got, err)
	}
}
