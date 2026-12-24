package model

import "testing"

func TestHarborPrepare(t *testing.T) {
	h := Harbor{Chart: "official", Version: "1.19.4", Namespace: "harbor", StorageClass: "longhorn", StorageGi: 40, NodePort: 30080}
	if err := h.Prepare([]KubeNode{{IP: []byte{192, 168, 50, 10}}}); err != nil {
		t.Fatal(err)
	}
	if h.Address != "192.168.50.10" {
		t.Fatal(h.Address)
	}
	h.NodePort = 80
	if h.Prepare([]KubeNode{{}}) == nil {
		t.Fatal("accepted invalid NodePort")
	}
}

func TestHarborWithoutNodePort(t *testing.T) {
	h := Harbor{Chart: "official", Version: "1.19.4", Namespace: "harbor", StorageClass: "longhorn", StorageGi: 40}
	if err := h.Prepare([]KubeNode{{IP: []byte{192, 168, 50, 10}}}); err != nil {
		t.Fatal(err)
	}
	if h.NodePort != 0 || h.Address != "" {
		t.Fatal(h)
	}
}
