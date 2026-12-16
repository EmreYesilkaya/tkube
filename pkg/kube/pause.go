package kube

import "github.com/hashicorp/go-version"

// PauseImage is the kubeadm pause tag for a Kubernetes release.
// Tags follow kubeadm's PauseVersion at each minor (registry.k8s.io/pause).
func PauseImage(kubeVersion string) string {
	parsed, err := version.NewVersion(kubeVersion)
	if err != nil {
		return "pause:3.9"
	}
	segments := parsed.Segments()
	minor := 0
	if len(segments) > 1 {
		minor = segments[1]
	}
	if len(segments) == 0 || segments[0] != 1 {
		return "pause:3.10.1"
	}
	switch {
	case minor <= 17:
		return "pause:3.1"
	case minor <= 20:
		return "pause:3.2"
	case minor == 21:
		return "pause:3.4.1"
	case minor == 22:
		return "pause:3.5"
	case minor == 23:
		return "pause:3.6"
	case minor == 24:
		return "pause:3.7"
	case minor == 25:
		return "pause:3.8"
	case minor <= 30:
		return "pause:3.9"
	case minor <= 33:
		return "pause:3.10"
	case minor <= 36:
		return "pause:3.10.1"
	default:
		return "pause:3.10.2"
	}
}
