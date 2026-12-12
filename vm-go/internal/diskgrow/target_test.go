package diskgrow

import "testing"

func TestTargetLimits(t *testing.T) {
	for _, tc := range []struct {
		current int64
		target  int
		valid   bool
	}{
		{64 * GiB, -1, false}, {64 * GiB, 63, false}, {64 * GiB, 64, false},
		{64 * GiB, 71, false}, {64 * GiB, 72, true}, {64*GiB + 512, 72, false},
		{64*GiB + 512, 73, true}, {1016 * GiB, 1024, true}, {1017 * GiB, 1024, false},
		{64 * GiB, 1025, false},
	} {
		if err := ValidateTarget(tc.current, tc.target); (err == nil) != tc.valid {
			t.Errorf("current=%d target=%d: %v", tc.current, tc.target, err)
		}
	}
	for _, target := range []int{0, 60, 64} {
		if needed, err := NeedsGrowth(64*GiB, target); needed || err != nil {
			t.Errorf("target=%d: needed=%v, %v", target, needed, err)
		}
	}
}
