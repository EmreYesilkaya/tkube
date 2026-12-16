package kube

import "testing"

func TestPauseImage(t *testing.T) {
	cases := []struct {
		kube string
		want string
	}{
		{"1.17.0", "pause:3.1"},
		{"1.18.4", "pause:3.2"},
		{"1.20.2", "pause:3.2"},
		{"1.21.14", "pause:3.4.1"},
		{"1.22.8", "pause:3.5"},
		{"1.23.17", "pause:3.6"},
		{"1.24.2", "pause:3.7"},
		{"1.25.0", "pause:3.8"},
		{"1.26.0", "pause:3.9"},
		{"1.29.14", "pause:3.9"},
		{"1.30.2", "pause:3.9"},
		{"1.31.0", "pause:3.10"},
		{"1.33.7", "pause:3.10"},
		{"1.34.2", "pause:3.10.1"},
		{"1.35.8", "pause:3.10.1"},
		{"1.36.8", "pause:3.10.1"},
		{"1.37.4", "pause:3.10.2"},
	}
	for _, tc := range cases {
		if got := PauseImage(tc.kube); got != tc.want {
			t.Errorf("PauseImage(%s) = %s, want %s", tc.kube, got, tc.want)
		}
	}
}
