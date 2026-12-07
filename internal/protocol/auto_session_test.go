package protocol

import "testing"

func TestEffectiveMaxConcurrent(t *testing.T) {
	cases := []struct {
		name string
		cfg  *DeviceToolConfig
		want int
	}{
		{name: "nil config returns default 3", cfg: nil, want: 3},
		{name: "zero returns default 3", cfg: &DeviceToolConfig{MaxConcurrent: 0}, want: 3},
		{name: "negative returns default 3", cfg: &DeviceToolConfig{MaxConcurrent: -1}, want: 3},
		{name: "min 1 preserved", cfg: &DeviceToolConfig{MaxConcurrent: 1}, want: 1},
		{name: "16 preserved", cfg: &DeviceToolConfig{MaxConcurrent: 16}, want: 16},
		{name: "max 32 preserved", cfg: &DeviceToolConfig{MaxConcurrent: 32}, want: 32},
		{name: "over 32 clamped to 32", cfg: &DeviceToolConfig{MaxConcurrent: 33}, want: 32},
		{name: "far over 32 clamped to 32", cfg: &DeviceToolConfig{MaxConcurrent: 100}, want: 32},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffectiveMaxConcurrent(tc.cfg); got != tc.want {
				t.Fatalf("EffectiveMaxConcurrent(%+v) = %d, want %d", tc.cfg, got, tc.want)
			}
		})
	}
}
