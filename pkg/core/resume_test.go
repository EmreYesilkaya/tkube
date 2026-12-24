package core

import (
	"net"
	"testing"

	"com.github.tunahansezen/tkube/pkg/config/model"
)

func TestPendingNodes(t *testing.T) {
	nodes := model.KubeNodes{Nodes: []model.KubeNode{
		{Hostname: "node1", IP: net.ParseIP("192.168.50.10"), KubeType: "master"},
		{Hostname: "node2", IP: net.ParseIP("192.168.50.20"), KubeType: "worker"},
		{Hostname: "node3", IP: net.ParseIP("192.168.50.30"), KubeType: "worker"},
	}}
	const master = `{"metadata":{"name":"node1","labels":{"node-role.kubernetes.io/control-plane":""}},"status":{"addresses":[{"type":"InternalIP","address":"192.168.50.10"}]}}`
	const worker = `{"metadata":{"name":"node2"},"status":{"conditions":[{"type":"Ready","status":"False"}],"addresses":[{"type":"InternalIP","address":"192.168.50.20"}]}}`
	const other = `{"metadata":{"name":"node3"},"status":{"addresses":[{"type":"InternalIP","address":"192.168.50.30"}]}}`
	for _, tc := range []struct {
		name, items string
		count       int
	}{
		{"before worker join", master, 2},
		{"do not rejoin NotReady worker", master + "," + worker, 1},
		{"all joined", master + "," + worker + "," + other, 0},
		{"wrong cluster", worker, -1},
		{"malformed response", "invalid", -1},
		{"wrong IP", master + `,{"metadata":{"name":"node2"},"status":{"addresses":[{"type":"InternalIP","address":"192.168.50.99"}]}}`, -1},
		{"wrong role", master + `,{"metadata":{"name":"node2","labels":{"node-role.kubernetes.io/control-plane":""}},"status":{"addresses":[{"type":"InternalIP","address":"192.168.50.20"}]}}`, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := pendingNodes(nodes, `{"items":[`+tc.items+`]}`)
			if tc.count < 0 {
				if err == nil {
					t.Fatal("unsafe resume accepted")
				}
				return
			}
			if err != nil || len(p.Nodes) != tc.count {
				t.Fatalf("got %v, %v", p, err)
			}
			if tc.count == 1 && p.Nodes[0].Hostname != "node3" {
				t.Fatal("must join only node3")
			}
		})
	}
}
