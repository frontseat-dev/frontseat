package evaluate

import (
	"unique"
	"unsafe"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// keptWire is a message a session keeps, as protobuf writes it, with each
// text in it of sharedFrom bytes or more held once for the whole daemon and
// not in its own bytes: a template or a script that a plugin writes into
// the action of every module it is asked of is kept, and counted, once
// however many answers hold it. It is Bazel's weak interner
// (BlazeInterners.newWeakInterner), of Go's own (unique.Make): a text is
// let go once no answer and no request holds it.
//
// What it holds never changes once made, and is read by any number of
// goroutines at once.
type keptWire struct {
	// own is the message, without the bytes of each text shared.
	own []byte
	// shared are the texts left out of own, in the order they go in.
	shared []sharedText
}

// sharedText is a text left out of a kept message's own bytes, and where
// in them it goes.
type sharedText struct {
	at   int
	text unique.Handle[string]
}

// sharedFrom is how long a text is for it to be held once: one shorter
// costs more to point at than it saves.
const sharedFrom = 64

// keepWire keeps a message of the type desc describes, as protobuf wrote
// it (wire). Each string or bytes field of it, at any depth of its fields
// and their messages, of sharedFrom bytes or more, is held once; what is
// in a group, an extension or a field desc does not know is kept as it is. Where wire is not what desc says, which a
// message protobuf wrote of that type never is, the part that is not is
// kept as it is.
func keepWire(wire []byte, desc protoreflect.MessageDescriptor) keptWire {
	var held [16][2]int
	texts := spans(wire, desc, 0, held[:0])
	if len(texts) == 0 {
		return keptWire{own: wire}
	}
	left := len(wire)
	for _, text := range texts {
		left -= text[1] - text[0]
	}
	out := keptWire{own: make([]byte, 0, left), shared: make([]sharedText, 0, len(texts))}
	from := 0
	for _, text := range texts {
		out.own = append(out.own, wire[from:text[0]]...)
		// unique.Make copies a text it does not hold yet, so wire is
		// neither kept by it nor copied for a text it holds already.
		out.shared = append(out.shared, sharedText{at: len(out.own), text: unique.Make(unsafe.String(&wire[text[0]], text[1]-text[0]))})
		from = text[1]
	}
	out.own = append(out.own, wire[from:]...)
	return out
}

// spans appends to out where each text of sharedFrom bytes or more is in
// wire, a message of the type desc describes that starts at base.
func spans(wire []byte, desc protoreflect.MessageDescriptor, base int, out [][2]int) [][2]int {
	fields := desc.Fields()
	for at := 0; at < len(wire); {
		number, kind, n := protowire.ConsumeTag(wire[at:])
		if n < 0 {
			return out
		}
		at += n
		if kind != protowire.BytesType {
			n = protowire.ConsumeFieldValue(number, kind, wire[at:])
			if n < 0 {
				return out
			}
			at += n
			continue
		}
		value, n := protowire.ConsumeBytes(wire[at:])
		if n < 0 {
			return out
		}
		start := at + n - len(value)
		at += n
		field := fields.ByNumber(number)
		switch {
		case field == nil:
		case field.Kind() == protoreflect.MessageKind:
			out = spans(value, field.Message(), base+start, out)
		case (field.Kind() == protoreflect.StringKind || field.Kind() == protoreflect.BytesKind) && len(value) >= sharedFrom:
			out = append(out, [2]int{base + start, base + start + len(value)})
		}
	}
	return out
}

// bytes is the message whole, as protobuf wrote it: own itself where
// nothing is shared, and otherwise made anew.
func (w keptWire) bytes() []byte {
	if len(w.shared) == 0 {
		return w.own
	}
	size := len(w.own)
	for _, each := range w.shared {
		size += len(each.text.Value())
	}
	out := make([]byte, 0, size)
	from := 0
	for _, each := range w.shared {
		out = append(out, w.own[from:each.at]...)
		out = append(out, each.text.Value()...)
		from = each.at
	}
	return append(out, w.own[from:]...)
}

// wireCount counts the bytes kept messages hold: each one's own bytes,
// what each says of where a text goes, and each text they share once,
// however many hold it.
type wireCount struct {
	bytes int64
	texts map[unique.Handle[string]]struct{}
}

func (c *wireCount) add(w keptWire) {
	c.bytes += int64(len(w.own)) + int64(len(w.shared))*int64(unsafe.Sizeof(sharedText{}))
	for _, each := range w.shared {
		if c.texts == nil {
			c.texts = map[unique.Handle[string]]struct{}{}
		}
		if _, seen := c.texts[each.text]; !seen {
			c.texts[each.text] = struct{}{}
			c.bytes += int64(len(each.text.Value()))
		}
	}
}
