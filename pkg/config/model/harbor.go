package model

import (
	"fmt"
	"net/url"
	"regexp"
)

type Harbor struct {
	Enabled      bool   `yaml:"enabled"`
	Chart        string `yaml:"chart"`
	Version      string `yaml:"version"`
	Namespace    string `yaml:"namespace"`
	Address      string `yaml:"address"`
	StorageClass string `yaml:"storageClass"`
	StorageGi    int    `yaml:"storageGi"`
	NodePort     int    `yaml:"nodePort,omitempty"`
}

func (h *Harbor) Prepare(nodes []KubeNode) error {
	if len(nodes) == 0 {
		return fmt.Errorf("Harbor requires a control plane")
	}
	if h.NodePort != 0 && h.Address == "" {
		h.Address = nodes[0].IP.String()
	}
	label := regexp.MustCompile("^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$")
	if !label.MatchString(h.Namespace) || !label.MatchString(h.StorageClass) || h.Address != "" && !regexp.MustCompile("^[a-zA-Z0-9][-a-zA-Z0-9.]*$").MatchString(h.Address) {
		return fmt.Errorf("invalid Harbor namespace, storage class or address")
	}
	if h.NodePort != 0 && (h.NodePort < 30000 || h.NodePort > 32767) || h.StorageGi < 1 {
		return fmt.Errorf("invalid Harbor port or storage")
	}
	if !regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+$").MatchString(h.Version) || (h.Chart != "official" && !regexp.MustCompile("^/[a-zA-Z0-9_./-]+$").MatchString(h.Chart)) {
		return fmt.Errorf("Harbor requires a pinned chart version and official or absolute chart path")
	}
	if u, err := url.Parse(h.Chart); err != nil || u.Scheme != "" && u.Scheme != "https" {
		return fmt.Errorf("invalid Harbor chart")
	}
	return nil
}
