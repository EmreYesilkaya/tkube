package core

import (
	cfg "com.github.tunahansezen/tkube/pkg/config"
	conn "com.github.tunahansezen/tkube/pkg/connection"
	"com.github.tunahansezen/tkube/pkg/constant"
	"com.github.tunahansezen/tkube/pkg/os"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

func CheckHarbor(only, skip bool) {
	h := &cfg.DeploymentCfg.Harbor
	if !h.Enabled {
		if only {
			os.Exit("Enable harbor first", 1)
		}
		return
	}
	if skip {
		os.Exit("Harbor requires a full cluster installation", 1)
	}
	if err := h.Prepare(cfg.DeploymentCfg.GetMasterKubeNodes()); err != nil {
		os.Exit(err.Error(), 1)
	}
}

func InstallHarbor() {
	h := cfg.DeploymentCfg.Harbor
	if !h.Enabled {
		return
	}
	master := cfg.DeploymentCfg.GetMasterKubeNodes()[0]
	client, err := conn.CreateSshConnection(conn.Nodes[master.IP.String()])
	if err != nil {
		os.Exit(err.Error(), 1)
		return
	}
	run := func(command, input string) string {
		s, e := client.NewSession()
		if e != nil {
			os.Exit(e.Error(), 1)
			return ""
		}
		defer s.Close()
		s.Stdin = strings.NewReader(input)
		out, e := s.Output(command)
		if e != nil {
			os.Exit("Harbor remote command failed: "+e.Error(), 1)
		}
		return strings.TrimSpace(string(out))
	}
	dir := "$HOME/.tkube/harbor"
	run("umask 077; mkdir -p "+dir, "")
	password := run("if test -f "+dir+"/admin.password; then cat "+dir+"/admin.password; fi", "")
	if password == "" {
		b := make([]byte, 32)
		if _, err = rand.Read(b); err != nil {
			os.Exit(err.Error(), 1)
		}
		password = base64.RawURLEncoding.EncodeToString(b)
		run("umask 077; cat > "+dir+"/admin.password", password+"\n")
	}
	expose := harborExposure(h.NodePort)
	registry := fmt.Sprintf("%s:%d", h.Address, h.NodePort)
	serviceIP := func() string {
		return run("kubectl -n "+h.Namespace+" get service harbor --ignore-not-found -o jsonpath='{.spec.clusterIP}'", "")
	}
	if h.NodePort == 0 {
		registry = "harbor." + h.Namespace + ".svc"
		if ip := net.ParseIP(serviceIP()); ip != nil {
			registry = ip.String()
		}
	}
	values := map[string]any{
		"expose":              expose,
		"externalURL":         "http://" + registry,
		"harborAdminPassword": password,
		"persistence":         map[string]any{"enabled": true, "persistentVolumeClaim": map[string]any{"registry": map[string]any{"storageClass": h.StorageClass, "size": fmt.Sprintf("%dGi", h.StorageGi)}, "database": map[string]any{"storageClass": h.StorageClass}, "redis": map[string]any{"storageClass": h.StorageClass}, "jobservice": map[string]any{"jobLog": map[string]any{"storageClass": h.StorageClass}}}},
		"trivy":               map[string]any{"enabled": false},
	}
	data, err := json.Marshal(values)
	if err != nil {
		os.Exit(err.Error(), 1)
	}
	chart := "harbor --repo https://helm.goharbor.io --version " + h.Version
	localChart := h.Chart
	if IsoPath != "" && h.Chart == "official" {
		localChart = fmt.Sprintf("%s/harbor/harbor-%s.tgz", constant.IsoMountDir, h.Version)
	}
	if strings.HasPrefix(localChart, "/") {
		version := run("helm show chart "+localChart+" | awk '/^version:/ {print $2; exit}'", "")
		if version != h.Version {
			os.Exit("Local Harbor chart version does not match configuration", 1)
		}
		chart = localChart
	} else if h.Chart != "official" {
		os.Exit("Use official or an absolute chart path", 1)
	}
	fmt.Println("Installing Harbor")
	install := "helm upgrade --install harbor " + chart + " --namespace " + h.Namespace + " --create-namespace --wait --timeout 20m -f -"
	run(install, string(data))
	if h.NodePort == 0 {
		// Node processes do not normally resolve Kubernetes service DNS.
		// Advertise the assigned IP for the registry token endpoint as well.
		ip := net.ParseIP(serviceIP())
		if ip == nil || ip.To4() == nil {
			os.Exit("Harbor requires an IPv4 ClusterIP", 1)
			return
		}
		if registry != ip.String() {
			registry = ip.String()
			values["externalURL"] = "http://" + registry
			data, err = json.Marshal(values)
			if err != nil {
				os.Exit(err.Error(), 1)
				return
			}
			run(install, string(data))
		}
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return client.Dial(network, address)
	}}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	base := "http://" + registry
	req, _ := http.NewRequest("GET", base+"/api/v2.0/projects?name=tkube", nil)
	req.SetBasicAuth("admin", password)
	resp, err := httpClient.Do(req)
	if err != nil {
		os.Exit(err.Error(), 1)
		return
	}
	var projects []struct{ Name string }
	err = json.NewDecoder(resp.Body).Decode(&projects)
	resp.Body.Close()
	if resp.StatusCode != 200 || err != nil {
		os.Exit("Harbor project lookup failed", 1)
	}
	found := false
	for _, project := range projects {
		if project.Name == "tkube" {
			found = true
		}
	}
	if !found {
		req, _ = http.NewRequest("POST", base+"/api/v2.0/projects", strings.NewReader(`{"project_name":"tkube","public":false}`))
		req.SetBasicAuth("admin", password)
		req.Header.Set("Content-Type", "application/json")
		resp, err = httpClient.Do(req)
		if err != nil {
			os.Exit(err.Error(), 1)
			return
		}
		resp.Body.Close()
		if resp.StatusCode != 201 {
			os.Exit(fmt.Sprintf("Harbor project creation HTTP %d", resp.StatusCode), 1)
		}
	}
	for _, node := range cfg.DeploymentCfg.GetKubeNodes() {

		hosts := fmt.Sprintf("server = \"http://%s\"\n[host.\"http://%s\"]\n  capabilities = [\"pull\", \"resolve\", \"push\"]\n", registry, registry)
		encoded := base64.StdEncoding.EncodeToString([]byte(hosts))
		command := fmt.Sprintf(`set -e
dir=/etc/containerd/certs.d/%s
sudo mkdir -p "$dir"
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
echo %s | base64 -d > "$tmp"
changed=0
marker=/etc/containerd/.tkube-registry-restart-required
if ! sudo cmp -s "$tmp" "$dir/hosts.toml"; then
 sudo touch "$marker"
 sudo install -m 644 "$tmp" "$dir/hosts.toml"
 changed=1
fi
cfg=/etc/containerd/config.toml
line=$(sudo awk '
 /^[[:space:]]*\[/ { registry = ($0 ~ /\.registry\][[:space:]]*$/) }
 registry && /^[[:space:]]*config_path[[:space:]]*=/ {print NR}
' "$cfg")
case "$line" in
 ""|*[!0-9]*) echo "Missing or ambiguous containerd registry config_path" >&2; exit 1 ;;
esac
value=$(sudo sed -n "${line}p" "$cfg" | cut -d= -f2- | tr -d "[:space:]")
case "$value" in
 '""'|"''")
 sudo touch "$marker"
 sudo sed -i "${line}c\\      config_path = \"/etc/containerd/certs.d\"" "$cfg"
 changed=1 ;;
 '"/etc/containerd/certs.d"'|"'/etc/containerd/certs.d'") ;;
 *) echo "Custom containerd registry config_path preserved" >&2; exit 1 ;;
esac
if [ "$changed" = 1 ] || sudo test -e "$marker"; then
 test "$(systemctl show containerd -p KillMode --value)" = process || { echo "Check containerd KillMode" >&2; exit 1; }
 sudo systemctl restart containerd
 for i in $(seq 1 30); do
  if sudo crictl --runtime-endpoint unix:///run/containerd/containerd.sock info >/dev/null 2>&1; then sudo rm -f "$marker"; exit 0; fi
  sleep 2
 done
 exit 1
fi`, registry, encoded)
		os.RunCommandOn(command, node.IP, true)
	}

	fmt.Printf("Harbor ready\nHarbor UI: %s/\n", base)
	if h.NodePort != 0 {
		fmt.Printf("NodePort: %d/TCP\n", h.NodePort)
	} else {
		fmt.Println("ClusterIP (cluster only)")
	}
	fmt.Printf("User: admin\nPassword: %s\nProject: tkube\n", password)
}

func harborExposure(port int) map[string]any {
	expose := map[string]any{"type": "clusterIP", "tls": map[string]any{"enabled": false}}
	if port != 0 {
		expose["type"] = "nodePort"
		expose["nodePort"] = map[string]any{"ports": map[string]any{"http": map[string]any{"nodePort": port}}}
	}
	return expose
}
