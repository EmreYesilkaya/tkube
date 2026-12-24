package kube

import (
	"testing"
	"time"
)

func TestPodWaitTimeout(t *testing.T) {
	for ns, want := range map[string]time.Duration{"longhorn-system": 15 * time.Minute, "kube-system": 5 * time.Minute} {
		if got := podWaitTimeout([]string{ns}); got != want {
			t.Errorf("%s: got %v, want %v", ns, got, want)
		}
	}
}

func TestPendingPods(t *testing.T) {
	output := "kube-system calico 0/1 Running\nkube-system dns 1/1 Running\nkube-system job 0/1 Completed\nother kube-system-name 0/1 Pending"
	for _, tc := range []struct {
		names []string
		want  int
	}{
		{nil, 1}, {[]string{"dns"}, 0}, {[]string{"calico", "absent"}, 2},
	} {
		got := pendingPods(output, []string{"kube-system"}, tc.names)
		if len(got) != tc.want {
			t.Fatalf("%v: %v", tc.names, got)
		}
	}
	if len(pendingPods("", []string{"longhorn-system"}, nil)) == 0 {
		t.Fatal("empty namespace reported ready")
	}
}
