package main

import (
	"math"
	"testing"
	"time"
)

func TestRetryBackoffSequence(t *testing.T) {
	cases := []struct {
		attempt uint64
		want    time.Duration
	}{
		{0, 2 * time.Second},
		{1, 2 * time.Second},
		{2, 4 * time.Second},
		{3, 8 * time.Second},
		{4, 16 * time.Second},
		{5, 32 * time.Second},
		{6, 60 * time.Second},
		{7, 60 * time.Second},
		{100, 60 * time.Second},
	}

	for _, tc := range cases {
		if got := retryBackoff(tc.attempt); got != tc.want {
			t.Errorf(
				"retryBackoff(%d) = %s, want %s",
				tc.attempt,
				got,
				tc.want,
			)
		}
	}
}

func TestRetryBackoffNeverOverflows(t *testing.T) {
	attempts := []uint64{
		math.MaxUint64,
		math.MaxUint64 - 1,
		1 << 62,
	}

	for _, attempt := range attempts {
		if got := retryBackoff(attempt); got != retryMaxDelay {
			t.Errorf(
				"retryBackoff(%d) = %s, want %s",
				attempt,
				got,
				retryMaxDelay,
			)
		}
	}
}
