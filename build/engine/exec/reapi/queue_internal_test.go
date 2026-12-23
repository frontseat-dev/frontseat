package reapi

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestGridQueueTimeRequiresOrderedTimestamps(t *testing.T) {
	first := timestamppb.New(time.Unix(1, 0))
	last := timestamppb.New(time.Unix(4, 0))
	invalid := &timestamppb.Timestamp{Nanos: -1}
	for _, pair := range [][2]*timestamppb.Timestamp{{nil, last}, {first, nil}, {invalid, last}, {first, invalid}, {last, first}} {
		if got := queueTime(pair[0], pair[1]); got != nil {
			t.Errorf("queue time %v from %v", *got, pair)
		}
	}
	if wait := queueTime(first, last); wait == nil || *wait != 3*time.Second {
		t.Fatal("missing three second wait")
	}
	if wait := queueTime(first, first); wait == nil || *wait != 0 {
		t.Fatal("missing measured zero")
	}
}
