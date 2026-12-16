package kube

import "testing"

func TestKubeadmConfigAPIVersion(t *testing.T) {
	cases := []struct {
		kube string
		want string
	}{
		{"1.17.0", "kubeadm.k8s.io/v1beta2"},
		{"1.19.16", "kubeadm.k8s.io/v1beta2"},
		{"1.20.0", "kubeadm.k8s.io/v1beta3"},
		{"1.34.2", "kubeadm.k8s.io/v1beta3"},
		{"1.36.8", "kubeadm.k8s.io/v1beta3"},
		{"1.37.0", "kubeadm.k8s.io/v1beta4"},
		{"1.37.4", "kubeadm.k8s.io/v1beta4"},
	}
	for _, tc := range cases {
		if got := kubeadmConfigAPIVersion(tc.kube); got != tc.want {
			t.Errorf("kubeadmConfigAPIVersion(%s) = %s, want %s", tc.kube, got, tc.want)
		}
	}
}
