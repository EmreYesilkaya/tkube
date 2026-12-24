package core

import (
	"net"
	"strings"
	"testing"

	"com.github.tunahansezen/tkube/pkg/config/model"
)

func TestSixNodeUFW(t *testing.T) {
	var nodes []model.KubeNode
	for i := 1; i <= 6; i++ {
		role := "master"
		if i > 3 {
			role = "worker"
		}
		nodes = append(nodes, model.KubeNode{Interface: "ens192", IP: net.IPv4(10, 8, 1, byte(i)), KubeType: role})
	}
	rules, err := clusterRules(nodes, "10.244.0.0/16", net.ParseIP("10.8.1.9"))
	if err != nil {
		t.Fatal(err)
	}
	control, worker := strings.Join(rules[0], "\n"), strings.Join(rules[5], "\n")
	for _, s := range []string{"from 10.8.1.2 to 10.8.1.1 port 2379,2380", "from 10.8.1.6 to 10.8.1.9 port 6443", "proto vrrp"} {
		if !strings.Contains(control, s) {
			t.Error(s)
		}
	}
	if strings.Contains(worker, "2379") || strings.Contains(worker, "proto vrrp") || !strings.Contains(worker, "on ens192 from 10.8.1.1 to 10.8.1.6 port 179,10250") {
		t.Fatal("worker scope incorrect")
	}
	for _, cidr := range []string{"0.0.0.0/0", "10.8.1.0/24", "10.244.0.1/16"} {
		if _, err := clusterRules(nodes, cidr, nil); err == nil {
			t.Error(cidr)
		}
	}
	nodes[2].Interface = "eth1; invalid"
	if _, err := clusterRules(nodes, "10.244.0.0/16", nil); err == nil {
		t.Fatal("invalid interface")
	}
}
