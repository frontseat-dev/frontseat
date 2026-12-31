// Copyright (c) Meta Platforms, Inc. and affiliates.
// Adapted from Buck2 903bfd7a61 dice/dice/src/storage.rs
// under the MIT license in compare/LICENSE-MIT.

package dice

import (
	"bytes"
	"maps"
	"testing"
	"time"
)

func initialPageSample() *Engine[struct{}] {
	e := NewEngine[struct{}]()
	e.paging = new(pagingMetrics)
	const us = time.Microsecond
	e.paging.recordRead("A", pageMatch, pageInSample{10 * us, 20 * us, 100, 1000}, nil)
	return e
}

func TestBuck2PageInMetricsBreakdown(t *testing.T) {
	const us = time.Microsecond
	e := initialPageSample()
	e.paging.recordRead("A", pageValidated, pageInSample{5 * us, 5 * us, 50, 500}, nil)
	e.paging.recordRead("B", pageRecomputed, pageInSample{1 * us, 2 * us, 3, 30}, nil)
	want := map[string]PageInMetrics{
		"A": {Count: 2, FetchTime: 15 * us, DecodeTime: 25 * us, Bytes: 150, RestoredBytes: 1500},
		"B": {Count: 1, FetchTime: us, DecodeTime: 2 * us, Bytes: 3, RestoredBytes: 30},
	}
	got := e.PageInMetrics()
	if !maps.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	delete(got, "A")
	if !maps.Equal(e.PageInMetrics(), want) {
		t.Fatal("snapshot mutates engine counters")
	}
}

func TestBuck2PageInMetricsRestoredBytesCanNetNegative(t *testing.T) {
	const us = time.Microsecond
	e := initialPageSample()
	e.paging.recordRead("A", pageMatch, pageInSample{10 * us, 20 * us, 100, -1500}, nil)
	if got := e.PageInMetrics()["A"].RestoredBytes; got != -500 {
		t.Fatalf("net restored bytes %d, want -500", got)
	}
}

type measuredPage struct{}

func (measuredPage) Compute(*Computations[*pageCalls]) ([]byte, error) { return []byte("sample"), nil }
func (measuredPage) Equal(a, b []byte) bool                            { return bytes.Equal(a, b) }
func (measuredPage) EncodeValue(v []byte) ([]byte, error)              { return v, nil }
func (measuredPage) DecodeValue(data []byte) ([]byte, error) {
	// The restored buffer keeps spare capacity. The six-byte encoded size
	// cannot be substituted for the number of bytes this decoder retained.
	v := make([]byte, len(data), max(len(data), 16))
	copy(v, data)
	return v, nil
}
func (k measuredPage) DecodeValueMeasured(data []byte) ([]byte, int64, error) {
	v, err := k.DecodeValue(data)
	return v, int64(cap(v)), err
}

func TestPageInMetricsOnlyCountSuccessfulHydrations(t *testing.T) {
	s := newPageCase(t)
	if len(s.engine.PageInMetrics()) != 0 {
		t.Fatal("new engine has samples")
	}
	read := func() {
		tx := s.update(t, 0)
		defer tx.Close()
		if v, err := Compute(tx, measuredPage{}); err != nil || string(v) != "sample" {
			t.Fatal(v, err)
		}
		checkPage(t, tx, numberKey{id: 1}, 100)
		checkPage(t, tx, numberKey{id: 2, fail: true}, 200)
	}
	read()
	s.evict(t, 3)
	if len(s.engine.PageInMetrics()) != 0 {
		t.Fatal("eviction recorded page-in samples")
	}
	read()
	got := s.engine.PageInMetrics()
	measured, plain := got["dice.measuredPage"], got["dice.numberKey"]
	if len(got) != 2 || measured.Count != 1 || measured.Bytes != 6 || measured.RestoredBytes != 16 || plain.Count != 1 || plain.Bytes != 8 || plain.RestoredBytes != 0 {
		t.Fatalf("page-in metrics: %+v", got)
	}
	s.checkIO(t, PagingIO{BytesWritten: 22, BytesRead: 22, Match: 2})
}
