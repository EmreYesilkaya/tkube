package core

import (
	"fmt"
	"net"
	"regexp"
	"strings"

	cfg "com.github.tunahansezen/tkube/pkg/config"
	"com.github.tunahansezen/tkube/pkg/config/model"
	"com.github.tunahansezen/tkube/pkg/os"
)

// Generate IPv4 rules only for the inventory's cluster interfaces and endpoints.
// NodePorts for external clients remain an operator decision.
func clusterRules(nodes []model.KubeNode, pods string, vip net.IP) ([][]string, error) {
	ip, network, err := net.ParseCIDR(pods)
	if err != nil || ip.To4() == nil || !ip.IsPrivate() || network.String() != pods {
		return nil, fmt.Errorf("expected a private IPv4 pod subnet, got %q", pods)
	}
	bits, _ := network.Mask.Size()
	if bits < 8 || (ip[0] == 172 && bits < 12) || (ip[0] == 192 && bits < 16) {
		return nil, fmt.Errorf("pod subnet too broad")
	}
	valid := regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$")
	seen := map[string]bool{}
	for _, n := range nodes {
		if n.IP.To4() == nil || !n.IP.IsGlobalUnicast() || network.Contains(n.IP) || seen[n.IP.String()] || !valid.MatchString(n.Interface) || (n.KubeType != "master" && n.KubeType != "worker") {
			return nil, fmt.Errorf("invalid or duplicate node address, role or interface on %s", n.Hostname)
		}
		seen[n.IP.String()] = true
	}
	if vip != nil && (vip.To4() == nil || !vip.IsGlobalUnicast() || seen[vip.String()] || network.Contains(vip)) {
		return nil, fmt.Errorf("invalid keepalived IP")
	}
	result := make([][]string, len(nodes))
	for i, n := range nodes {
		add := func(rule string) { result[i] = append(result[i], "sudo ufw "+rule+" comment tkube") }
		add("route allow from " + pods + " to " + pods)
		for j, peer := range nodes {
			if i == j {
				continue
			}
			src := "allow in on " + n.Interface + " from " + peer.IP.String() + " to "
			dst := "route allow in on cali+ out on " + n.Interface + " from " + pods + " to "
			add(src + n.IP.String() + " port 179,10250 proto tcp")
			add(dst + peer.IP.String() + " port 10250 proto tcp")
			if n.KubeType == "master" {
				add(src + n.IP.String() + " port 6443 proto tcp")
				if vip != nil {
					add(src + vip.String() + " port 6443 proto tcp")
				}
				if peer.KubeType == "master" {
					add(src + n.IP.String() + " port 2379,2380 proto tcp")
					if vip != nil {
						add(src + "224.0.0.18 proto vrrp")
					}
				}
			}
			if peer.KubeType == "master" {
				add(dst + peer.IP.String() + " port 6443 proto tcp")
			}
		}
		if vip != nil {
			add("route allow in on cali+ out on " + n.Interface + " from " + pods + " to " + vip.String() + " port 6443 proto tcp")
		}
	}
	return result, nil
}

func ConfigureClusterUFW(nodes model.KubeNodes) {
	var vip net.IP
	if cfg.DeploymentCfg.Keepalived.Enabled {
		vip = cfg.DeploymentCfg.Keepalived.VirtualIP
	}
	rules, err := clusterRules(nodes.Nodes, cfg.DeploymentCfg.Kubernetes.PodSubnet, vip)
	if err != nil {
		os.Exit(err.Error(), 1)
		return
	}
	active := make([]bool, len(nodes.Nodes))
	for i, node := range nodes.Nodes {
		status := os.RunCommandOn("if command -v ufw >/dev/null; then sudo env LC_ALL=C ufw status; else echo unavailable; fi", node.IP, true)
		active[i] = strings.HasPrefix(status, "Status: active")
		if !active[i] {
			fmt.Println("No active UFW on", node.Hostname, "- verify external firewall rules separately")
			continue
		}
		os.RunCommandOn("ip -4 -o addr show dev "+node.Interface+" | grep -F ' "+node.IP.String()+"/' >/dev/null", node.IP, true)
	}
	for i, n := range nodes.Nodes {
		if active[i] {
			fmt.Println("Applying cluster UFW rules on", n.Hostname)
			os.RunCommandOn(strings.Join(rules[i], " && "), n.IP, true)
		}
	}
}

// A running manager is insufficient. The deployer may be restarting before
// the CSI provisioner or node plug-in has even been created.
func CheckHarborStorage() {
	if cfg.DeploymentCfg.Harbor.StorageClass == "longhorn" {
		waitForStorage(cfg.DeploymentCfg.GetMasterKubeNodes()[0].IP)
	}
}

func waitForStorage(ip net.IP) {
	fmt.Println("Checking Longhorn CSI provisioner and node plug-ins")
	os.RunCommandOn(`set -e
k() { kubectl -n longhorn-system --request-timeout=15s "$@"; }
for i in $(seq 1 60); do
 if k get deployment/csi-provisioner daemonset/longhorn-csi-plugin >/dev/null 2>&1; then break; fi
 sleep 5
done
if ! k get deployment/csi-provisioner daemonset/longhorn-csi-plugin >/dev/null; then
 k logs deploy/longhorn-driver-deployer -c longhorn-driver-deployer --tail=10 || true
 echo "Longhorn CSI missing: check control plane -> kubelet TCP 10250 and pod forwarding before retrying" >&2
 exit 1
fi
for resource in deployment/csi-provisioner daemonset/longhorn-csi-plugin deployment/csi-attacher; do
 kubectl -n longhorn-system rollout status "$resource" --timeout=300s
done
for i in $(seq 1 30); do
 expected=$(k get daemonset longhorn-csi-plugin -o jsonpath='{.status.desiredNumberScheduled}')
 registered=$(k get csinodes -o custom-columns=DRIVERS:.spec.drivers[*].name --no-headers | grep -c 'driver[.]longhorn[.]io' || true)
 if [ "$expected" -gt 0 ] && [ "$registered" -ge "$expected" ]; then exit 0; fi
 sleep 3
done
echo "Longhorn CSI node registration incomplete" >&2
exit 1`, ip, false)
}
