package core

import "testing"

func TestCalicoAutoVersion(t *testing.T) {
	prevKube, prevCalico := KubeVersion, CalicoVersion
	t.Cleanup(func() {
		KubeVersion = prevKube
		CalicoVersion = prevCalico
	})
	CalicoVersion = "auto"
	cases := []struct {
		kube string
		want string
	}{
		{"1.31.0", "3.27.2"},
		{"1.34.2", "3.31.2"},
		{"1.36.8", "3.31.2"},
		{"1.37.4", "3.33.1"},
	}
	for _, tc := range cases {
		KubeVersion = tc.kube
		if got := getCalicoVersion(); got != tc.want {
			t.Errorf("getCalicoVersion(%s) = %s, want %s", tc.kube, got, tc.want)
		}
	}
}
