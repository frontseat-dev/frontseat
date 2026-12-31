package dice

import (
	"maps"
	"time"
)

// MeasuredValueCodec optionally accounts for memory restored during decoding.
// DICE calls DecodeValueMeasured instead of DecodeValue. It must return an
// equivalent value and the net change in live bytes attributable to this
// decode alone. Releasing more memory than was allocated gives a negative
// delta. Codecs without local accounting should implement only ValueCodec.
type MeasuredValueCodec[T any] interface {
	ValueCodec[T]
	DecodeValueMeasured([]byte) (value T, restoredBytes int64, err error)
}

// PageInMetrics summarizes successful page loads of one key type. FetchTime
// covers PageStore.Get and DecodeTime covers the codec. Bytes counts encoded
// payloads. RestoredBytes sums signed deltas from MeasuredValueCodec only.
type PageInMetrics struct {
	Count                 uint64
	FetchTime, DecodeTime time.Duration
	Bytes                 uint64
	RestoredBytes         int64
}

// PageInMetrics returns a caller-owned snapshot of cumulative page loads,
// grouped by the same key type names as PagingStatus.
func (e *Engine[I]) PageInMetrics() map[string]PageInMetrics {
	e.mu.Lock()
	m := e.paging
	e.mu.Unlock()
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.byType)
}

type pageInSample struct {
	fetch, decode time.Duration
	bytes         uint64
	restored      int64
}

// A successful fetch always contributes to transfer totals. Only a usable
// value contributes to page-in counts, latency and restored memory.
func (m *pagingMetrics) recordRead(keyType string, phase pagePhase, s pageInSample, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.io.BytesRead += s.bytes
	if err != nil {
		return
	}
	switch phase {
	case pageMatch:
		m.io.Match++
	case pageValidated:
		m.io.AfterDependencyValidation++
	case pageRecomputed:
		m.io.AfterRecompute++
	}
	if m.byType == nil {
		m.byType = make(map[string]PageInMetrics)
	}
	entry := m.byType[keyType]
	entry.Count++
	entry.FetchTime += s.fetch
	entry.DecodeTime += s.decode
	entry.Bytes += s.bytes
	entry.RestoredBytes += s.restored
	m.byType[keyType] = entry
}
