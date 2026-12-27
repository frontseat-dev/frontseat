package buildclient

import (
	"errors"
	"io"
	"iter"
)

// receiver is a stream of a call that hands one message at a time, and
// io.EOF where it has ended, as a Connect server stream does to its
// client.
type receiver[T any] interface {
	Receive() (T, error)
}

// each hands a stream's messages one at a time, as they come, to its
// end; where it breaks, the error, last.
func each[T any](stream receiver[T]) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for {
			message, err := stream.Receive()
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				yield(message, err)
				return
			}
			if !yield(message, nil) {
				return
			}
		}
	}
}

// stream is a stream of a call as its client holds it: received, then
// closed.
type stream[T any] interface {
	receiver[T]
	Close() error
}

// flattened hands the items of every message of a stream one at a time,
// to the stream's end, and closes it; where opening it or reading it
// fails, the error, last.
func flattened[T, E any](open func() (stream[T], error), items func(T) []E) iter.Seq2[E, error] {
	return func(yield func(E, error) bool) {
		var none E
		opened, err := open()
		if err != nil {
			yield(none, err)
			return
		}
		defer opened.Close()
		for message, err := range each[T](opened) {
			if err != nil {
				yield(none, err)
				return
			}
			for _, item := range items(message) {
				if !yield(item, nil) {
					return
				}
			}
		}
	}
}
