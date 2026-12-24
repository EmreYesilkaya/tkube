package core

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"

	cfg "com.github.tunahansezen/tkube/pkg/config"
	"com.github.tunahansezen/tkube/pkg/config/model"
	"com.github.tunahansezen/tkube/pkg/os"
)

func longhornUIMatches(ip net.IP) bool {
	want := "ClusterIP:"
	if port := cfg.DeploymentCfg.Longhorn.NodePort; port != 0 {
		want = fmt.Sprintf("NodePort:%d", port)
	}
	actual := os.RunCommandOn("kubectl -n longhorn-system get service longhorn-frontend --ignore-not-found -o jsonpath='{.spec.type}:{.spec.ports[0].nodePort}'", ip, true)
	return strings.TrimSpace(actual) == want
}

// Read only the identity fields. A NotReady node is already a cluster member.
type registeredNode struct {
	Metadata struct {
		Name   string
		Labels map[string]string
	}
	Status struct {
		Addresses []struct{ Type, Address string }
	}
}

func pendingNodes(nodes model.KubeNodes, raw string) (model.KubeNodes, error) {
	var list struct{ Items []registeredNode }
	var pending model.KubeNodes
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return pending, err
	}
	masters := nodes.GetMasterKubeNodes()
	if len(masters) == 0 {
		return pending, fmt.Errorf("missing control plane")
	}
	for _, want := range nodes.Nodes {
		found := false
		for _, got := range list.Items {
			sameName := strings.EqualFold(got.Metadata.Name, want.Hostname)
			sameIP := false
			for _, addr := range got.Status.Addresses {
				if addr.Type == "InternalIP" && want.IP.Equal(net.ParseIP(addr.Address)) {
					sameIP = true
				}
			}
			if !sameName && !sameIP {
				continue
			}
			_, master := got.Metadata.Labels["node-role.kubernetes.io/control-plane"]
			_, legacy := got.Metadata.Labels["node-role.kubernetes.io/master"]
			if !sameName || !sameIP || (master || legacy) != (want.KubeType == "master") {
				return pending, fmt.Errorf("node identity mismatch for %s (%s), check hostname, InternalIP and role", want.Hostname, want.IP)
			}
			found = true
		}
		if !found {
			if want.IP.Equal(masters[0].IP) {
				return pending, fmt.Errorf("first control plane is not registered in this cluster")
			}
			pending.Nodes = append(pending.Nodes, want)
		}
	}
	return pending, nil
}

// EnsureClusterContext checks the client context before modifying a cluster.
func EnsureClusterContext(ip net.IP) {
	os.RunCommandOn(`set -e
expected=$(sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf get namespace kube-system -o jsonpath='{.metadata.uid}')
if test ! -e "$HOME/.kube/config"; then
 mkdir -p "$HOME/.kube"
 sudo install -m 600 -o "$(id -u)" -g "$(id -g)" /etc/kubernetes/admin.conf "$HOME/.kube/config"
fi
actual=$(kubectl --request-timeout=10s get namespace kube-system -o jsonpath='{.metadata.uid}')
test -n "$expected" && test "$actual" = "$expected" || { echo "Existing kubeconfig points to a different cluster; preserving it" >&2; exit 1; }`, ip, true)
}

// ResumeInstall only runs from the main install command, never add/recover.
// Failed SSH or API probes must not fall through to the destructive fresh install.
func ResumeInstall(nodes model.KubeNodes) bool {
	masters := nodes.GetMasterKubeNodes()
	if len(masters) == 0 {
		os.Exit("No control plane configured", 1)
		return true
	}
	ip := masters[0].IP
	state := os.RunCommandOn(`sudo sh -ec 'if test -s /etc/kubernetes/admin.conf; then echo initialized
 elif test -e /etc/kubernetes/pki/ca.key || test -e /etc/kubernetes/manifests/kube-apiserver.yaml || test -d /var/lib/etcd/member; then echo partial
 else echo fresh; fi'`, ip, true)
	switch state {
	case "fresh":
		for _, n := range nodes.Nodes {
			if os.RunCommandOn("sudo sh -ec 'if test -e /etc/kubernetes/kubelet.conf || test -e /etc/kubernetes/admin.conf || test -e /etc/kubernetes/manifests/kube-apiserver.yaml || test -d /var/lib/etcd/member; then echo existing; else echo clean; fi'", n.IP, true) != "clean" {
				os.Exit("Existing Kubernetes data on "+n.Hostname+"; refusing to reset the cluster", 1)
				return true
			}
		}
		return false
	case "initialized":
	default:
		os.Exit("Incomplete control plane state; preserving certificates and etcd. Check kubelet and the API before retrying.", 1)
		return true
	}
	fmt.Println("Existing control plane found. Checking API before resuming (no reset).")
	os.RunCommandOn(`test -s "$HOME/.tkube/config/kubeadm-config.yaml" || { echo "No TKube kubeadm config on control plane; refusing to modify this cluster" >&2; exit 1; }`, ip, true)
	const admin = "sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf --request-timeout=10s "
	os.RunCommandOn("for i in 1 2 3 4 5 6; do "+admin+"get --raw=/readyz >/dev/null 2>&1 && exit 0; sleep 5; done; echo 'Existing API not ready. No reset performed. Check kubelet and containerd.' >&2; exit 1", ip, true)
	os.RunCommandOn(admin+"-n kube-system get configmap kubeadm-config", ip, true)
	EnsureClusterContext(ip)
	pending, err := pendingNodes(nodes, os.RunCommandOn(admin+"get nodes -o json", ip, true))
	if err != nil {
		os.Exit(err.Error(), 1)
		return true
	}
	for _, node := range pending.Nodes {
		os.RunCommandOn("sudo sh -ec 'if test -e /etc/kubernetes/kubelet.conf || test -e /etc/kubernetes/admin.conf || test -d /var/lib/etcd/member; then echo \"Unregistered node has local Kubernetes state. Check its kubelet before retrying.\" >&2; exit 1; fi; command -v kubeadm >/dev/null'", node.IP, true)
		fmt.Println("Pending join:", node.Hostname)
	}
	multiMasterDeployment = len(masters) > 1
	initKubernetes(pending, false, true)
	os.RunCommandOn("kubectl wait --for=condition=Ready nodes --all --timeout=240s", ip, false)
	if cfg.DeploymentCfg.Longhorn.Enabled {
		deployed := os.RunCommandOn("helm list -n longhorn-system --deployed --filter '^longhorn$' -q", ip, true)
		if deployed != "longhorn" || !longhornUIMatches(ip) {
			installLonghorn(nodes)
		} else {
			waitForStorage(ip)
			printLonghornUI(ip)
		}
		os.RunCommandOn("kubectl -n longhorn-system rollout status daemonset/longhorn-manager --timeout=300s", ip, false)
	}
	if cfg.DeploymentCfg.Metrics.Enabled {
		if os.RunCommandOn("kubectl -n kube-system get deployment metrics-server --ignore-not-found -o name", ip, true) == "" {
			installMetrics(nodes)
		}
		os.RunCommandOn("kubectl -n kube-system rollout status deployment/metrics-server --timeout=180s", ip, false)
	}
	return true
}

func calicoInstalled(ip net.IP) bool {
	return os.RunCommandOn("kubectl -n kube-system get daemonset calico-node --ignore-not-found -o name", ip, true) != "" &&
		os.RunCommandOn("kubectl -n kube-system get deployment calico-kube-controllers --ignore-not-found -o name", ip, true) != ""
}
