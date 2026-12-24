package core

import (
	"embed"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	cfg "com.github.tunahansezen/tkube/pkg/config"
	"com.github.tunahansezen/tkube/pkg/config/model"
	"com.github.tunahansezen/tkube/pkg/config/templates"
	conn "com.github.tunahansezen/tkube/pkg/connection"
	"com.github.tunahansezen/tkube/pkg/constant"
	"com.github.tunahansezen/tkube/pkg/kube"
	"com.github.tunahansezen/tkube/pkg/os"
	"com.github.tunahansezen/tkube/pkg/path"
	"com.github.tunahansezen/tkube/pkg/util"
	"github.com/cloudflare/cfssl/csr"
	"github.com/cloudflare/cfssl/helpers"
	cfssl "github.com/cloudflare/cfssl/initca"
	"github.com/cloudflare/cfssl/signer"
	signerl "github.com/cloudflare/cfssl/signer/local"
	"github.com/guumaster/logsymbols"
	"github.com/hashicorp/go-version"
	log "github.com/sirupsen/logrus"
)

const (
	DefaultDockerVersion     = "28.5.2"
	DefaultContainerdVersion = "auto"
	DefaultEtcdVersion       = "3.5.25"
	DefaultKubeVersion       = "1.34.2"
	DefaultCalicoVersion     = "auto"
	DefaultHelmVersion       = constant.DefaultHelmVersion
	DefaultHelmfileVersion   = constant.DefaultHelmfileVersion
	DefaultDockerPrune       = false
	DefaultSkipImageLoad     = false
	DefaultLonghornVersion   = ""
)

var (
	//go:embed resources
	f                      embed.FS
	AuthMapStr             string // node1IP:node1SshUser:node1SshPass,node2IP:node2SshUser:node2SshPass...
	DockerVersion          string
	ContainerdVersion      string
	EtcdVersion            string
	KubeVersion            string
	CalicoVersion          string
	HelmVersion            string
	HelmfileVersion        string
	IsoPath                string
	etcdCompressedFile     string
	etcdUrl                string
	helmCompressedFile     string
	helmUrl                string
	helmfileCompressedFile string
	helmfileUrl            string
	DockerPrune            bool
	multiMasterDeployment  bool
	SkipImageLoad          bool
	LonghornVersion        string
	MetricsVersion         string
)

func Install(nodes model.KubeNodes, masterRecovery bool) {
	if nodes.IncludeMaster() {
		if masterRecovery {
			fmt.Println("Master-recovery started")
			multiMasterDeployment = true
		} else {
			switch len(nodes.GetMasterKubeNodes()) {
			case 1:
				fmt.Println("Single-master deployment started")
				multiMasterDeployment = false
			default:
				fmt.Println("Multi-master deployment started")
				multiMasterDeployment = true
			}
		}
	}
	handleAuthMap()
	addToEtcHosts(cfg.DeploymentCfg.GetKubeNodes())
	if IsoPath != "" {
		var firstMasterNode model.KubeNode
		for i, node := range nodes.Nodes {
			retireOnlinePackageLists(node.IP)
			if i == 0 {
				firstMasterNode = node
				os.UmountISO(constant.IsoMountDir, node.IP)
				os.MountISO(constant.IsoMountDir, IsoPath, node.IP)
				var repoAddress string
				if os.InstallerType == os.Apt {
					repoAddress = fmt.Sprintf("file://%s/repo ./", constant.IsoMountDir)
				} else if os.InstallerType == os.Yum || os.InstallerType == os.Dnf {
					repoAddress = fmt.Sprintf("file://%s/repo", constant.IsoMountDir)
				}
				os.AddRepository("tkube", "tkube", "tkube", repoAddress, "", node.IP)
				os.UpdateRepos(node.IP)
				os.InstallPackage("sshpass", node.IP)
				continue
			}
			isoFile := IsoPath[strings.LastIndex(IsoPath, "/")+1:]
			if !os.IsFileExistsOn(os.GetMd5On(IsoPath, firstMasterNode.IP), IsoPath, node.IP) {
				util.StartSpinner(fmt.Sprintf("Transferring \"%s\" file to \"%s\"", isoFile, node.IP))
				err := os.TransferFile(IsoPath, IsoPath, firstMasterNode.IP, node.IP)
				if err != nil {
					os.Exit(err.Error(), 1)
				}
				util.StopSpinner("", logsymbols.Success)
			} else {
				fmt.Printf("\"%s\" file exist on \"%s\"\n", isoFile, node.IP.String())
			}
			util.StartSpinner(fmt.Sprintf("Umounting previous iso dir \"%s\" if exists on \"%s\"", constant.IsoMountDir, node.IP))
			os.UmountISO(constant.IsoMountDir, node.IP)
			util.StopSpinner("", logsymbols.Success)
			util.StartSpinner(fmt.Sprintf("Mounting iso \"%s\" to dir \"%s\" on \"%s\"", IsoPath, constant.IsoMountDir, node.IP))
			os.MountISO(constant.IsoMountDir, IsoPath, node.IP)
			util.StopSpinner("", logsymbols.Success)
			var repoAddress string
			if os.InstallerType == os.Apt {
				repoAddress = fmt.Sprintf("file://%s/repo ./", constant.IsoMountDir)
			} else if os.InstallerType == os.Yum || os.InstallerType == os.Dnf {
				repoAddress = fmt.Sprintf("file://%s/repo", constant.IsoMountDir)
			}
			os.AddRepository("tkube", "tkube", "tkube", repoAddress, "", node.IP)
			os.UpdateRepos(node.IP)
		}
	}
	addCustomRepos(nodes)
	installPackages(nodes)
	installLonghornPrereqs(nodes)
	kubeInstReqMap := removeKubePackagesIfNecessary(nodes)
	prepareNodes(nodes)
	installDocker(nodes)
	installContainerd(nodes)
	installCriAndNerdctl(nodes)
	installKubePackages(nodes, kubeInstReqMap)
	if multiMasterDeployment {
		generateAndDistributeKubeAndEtcdCerts(nodes, masterRecovery)
		installEtcd(nodes)
	} else {
		for _, kubeNode := range nodes.GetMasterKubeNodes() {
			os.RunCommandOn("sudo service etcd stop || true", kubeNode.IP, true)
			os.RunCommandOn("sudo rm -rf /var/lib/etcd", kubeNode.IP, true)
		}
	}
	installHelm(nodes)
	installHelmfile(nodes)
	installHelmPlugins(nodes)
	if cfg.DeploymentCfg.Keepalived.Enabled {
		installKeepAliveD(nodes)
	}
	if IsoPath != "" && !SkipImageLoad {
		kubeSemVer, _ := version.NewVersion(KubeVersion)
		kube124Ver, _ := version.NewVersion("1.24")
		for _, node := range nodes.Nodes {
			util.StartSpinner(fmt.Sprintf("Loading images on \"%s\"", node.Hostname))
			if cfg.DeploymentCfg.Harbor.Enabled {
				os.RunCommandOn(fmt.Sprintf("set -e; test -s %s/harbor/images.list; while IFS= read -r name; do test -f \"%s/harbor/images/$name\"; sudo ctr -n=k8s.io images import \"%s/harbor/images/$name\"; done < %s/harbor/images.list", constant.IsoMountDir, constant.IsoMountDir, constant.IsoMountDir, constant.IsoMountDir), node.IP, true)
			}
			if kubeSemVer.GreaterThanOrEqual(kube124Ver) {
				os.RunCommandOn(fmt.Sprintf("ls -1 %s/kubernetes/images/*.tar | "+
					"xargs --no-run-if-empty -L 1 sudo ctr -n=k8s.io images import", constant.IsoMountDir),
					node.IP, true)
				os.RunCommandOn(fmt.Sprintf("ls -1 %s/calico/images/*.tar | "+
					"xargs --no-run-if-empty -L 1 sudo ctr -n=k8s.io images import", constant.IsoMountDir),
					node.IP, true)
				if cfg.DeploymentCfg.Longhorn.Enabled {
					os.RunCommandOn(fmt.Sprintf("ls -1 %s/longhorn/images/*.tar 2>/dev/null | "+
						"xargs --no-run-if-empty -L 1 sudo ctr -n=k8s.io images import", constant.IsoMountDir),
						node.IP, true)
				}
				if cfg.DeploymentCfg.Metrics.Enabled {
					os.RunCommandOn(fmt.Sprintf("ls -1 %s/metrics/images/*.tar 2>/dev/null | "+
						"xargs --no-run-if-empty -L 1 sudo ctr -n=k8s.io images import", constant.IsoMountDir),
						node.IP, true)
				}
			} else {
				os.RunCommandOn(fmt.Sprintf("ls -1 %s/kubernetes/images/*.tar | "+
					"xargs --no-run-if-empty -L 1 sudo docker load -i", constant.IsoMountDir),
					node.IP, true)
				os.RunCommandOn(fmt.Sprintf("ls -1 %s/calico/images/*.tar | "+
					"xargs --no-run-if-empty -L 1 sudo docker load -i", constant.IsoMountDir),
					node.IP, true)
				if cfg.DeploymentCfg.Longhorn.Enabled {
					os.RunCommandOn(fmt.Sprintf("ls -1 %s/longhorn/images/*.tar 2>/dev/null | "+
						"xargs --no-run-if-empty -L 1 sudo docker load -i", constant.IsoMountDir),
						node.IP, true)
				}
				if cfg.DeploymentCfg.Metrics.Enabled {
					os.RunCommandOn(fmt.Sprintf("ls -1 %s/metrics/images/*.tar 2>/dev/null | "+
						"xargs --no-run-if-empty -L 1 sudo docker load -i", constant.IsoMountDir),
						node.IP, true)
				}
			}
			util.StopSpinner("", logsymbols.Success)
		}
	}
	initKubernetes(nodes, masterRecovery, false)
	installLonghorn(nodes)
	installMetrics(nodes)
}

func handleAuthMap() {
	if AuthMapStr == "" {
		return
	}
	for _, authInfo := range strings.Split(AuthMapStr, ",") {
		authInfoSlice := strings.Split(authInfo, ":")
		if len(authInfoSlice) != 3 {
			os.Exit("Auth data invalid", 1)
		} else {
			err := conn.WriteSSHData(authInfoSlice[0], authInfoSlice[1], authInfoSlice[2], authInfoSlice[3])
			if err != nil {
				os.Exit(err.Error(), 1)
			}
		}
	}
}

func addToEtcHosts(nodes []model.KubeNode) {
	for _, kubeNode := range nodes {
		for _, h := range nodes {
			os.AppendLineOn(fmt.Sprintf("%s %s", h.IP, h.Hostname), "/etc/hosts", true, kubeNode.IP)
		}
	}
}

func prepareNodes(nodes model.KubeNodes) {
	alignNodeClocks(nodes)
	for _, kubeNode := range nodes.Nodes {
		os.RunCommandOn("sudo sysctl fs.inotify.max_user_watches=1048576", kubeNode.IP, true)
		os.RunCommandOn("sudo swapoff -a", kubeNode.IP, true)
		os.RunCommandOn("sudo sed -i '/swap/ s/^[^#]/#&/' /etc/fstab", kubeNode.IP, true)
		//os.RunCommandOn("sudo mkdir -p /sys/fs/cgroup/cpu,cpuacct", kubeNode.IP, true)
		//os.RunCommandOn("sudo mount -t cgroup -o cpu,cpuacct none /sys/fs/cgroup/cpu,cpuacct || true", kubeNode.IP, true)
		//os.RunCommandOn("sudo mkdir -p /sys/fs/cgroup/systemd", kubeNode.IP, true)
		//os.RunCommandOn("sudo mount -t cgroup -o none,name=systemd cgroup /sys/fs/cgroup/systemd || true", kubeNode.IP, true)
		if (os.OS == os.CentOS || os.OS == os.Rocky || os.OS == os.Redhat) && cfg.DeploymentCfg.CentOS.SetSelinuxPermissive {
			if os.IsSelinuxEnabled(kubeNode.IP) {
				util.StartSpinner("Setting SELinux to permissive mode")
				os.RunCommandOn("sudo setenforce 0", kubeNode.IP, true)
				os.RunCommandOn("sudo sed -i 's/^SELINUX=enforcing$/SELINUX=permissive/' /etc/selinux/config", kubeNode.IP, true)
				util.StopSpinner("", logsymbols.Success)
			} else {
				fmt.Printf("SELinux already disabled on \"%s\"\n", kubeNode.IP.String())
			}
		}
	}
}

func addCustomRepos(nodes model.KubeNodes) {
	if IsoPath != "" {
		log.Debugf("Skipping adding custom repo, because iso repo defined.")
		return
	}
	for _, kubeNode := range nodes.Nodes {
		for _, repo := range cfg.DeploymentCfg.CustomRepos {
			if !repo.Enabled {
				continue
			}
			util.StartSpinner(fmt.Sprintf("Adding custom repo on \"%s\"", kubeNode.IP))
			repoFields := strings.Fields(repo.Address)
			repoUrl := ""
			for _, field := range repoFields {
				if strings.HasPrefix(field, "http") {
					repoUrl = field
				}
			}
			if repoUrl != "" {
				if !conn.IsReachableURL(repoUrl) {
					os.Exit(fmt.Sprintf("Custom repo \"%s\" is not reachable!", repoUrl), 1)
				}
			}
			keyPath := os.AddGpgKey(repo.Key, repo.ShortName(), kubeNode.IP)
			os.AddRepository(repo.Name, repo.ShortName(), repo.ShortName(), repo.Address, keyPath, kubeNode.IP)
			util.StopSpinner("", logsymbols.Success)
		}
		os.RemoveRelatedRepoFiles("docker", kubeNode.IP)
		os.RemoveRelatedRepoFiles("kubernetes", kubeNode.IP)
		os.UpdateRepos(kubeNode.IP)
	}
}

func installPackages(nodes model.KubeNodes) {
	for _, packageName := range cfg.DeploymentCfg.Packages {
		for _, node := range nodes.Nodes {
			os.InstallPackage(packageName, node.IP)
		}
	}
}

func addDockerRepoOn(kubeNode model.KubeNode) {
	repo := cfg.DeploymentCfg.Docker.Repo
	if !repo.Enabled || IsoPath != "" {
		return
	}
	util.StartSpinner("Adding docker repo")
	keyPath := os.AddGpgKey(repo.Key, repo.ShortName(), kubeNode.IP)
	os.AddRepository(repo.Name, repo.ShortName(), repo.ShortName(), repo.Address, keyPath, kubeNode.IP)
	util.StopSpinner("", logsymbols.Success)
	os.UpdateRepos(kubeNode.IP)
}

func installDocker(nodes model.KubeNodes) {
	kubeSemVer, _ := version.NewVersion(KubeVersion)
	kube124Ver, _ := version.NewVersion("1.24")
	if kubeSemVer.GreaterThanOrEqual(kube124Ver) && !cfg.DeploymentCfg.Docker.Enabled {
		// containerd.io is installed from the docker repo
		for _, kubeNode := range nodes.Nodes {
			addDockerRepoOn(kubeNode)
		}
		return
	}
	repo := cfg.DeploymentCfg.Docker.Repo
	for _, kubeNode := range nodes.Nodes {
		isoPathDefined := IsoPath != ""
		if isoPathDefined {
			log.Debugf("Skipping to add docker repo on %s. Because iso repo defined.", kubeNode.IP.String())
		}
		if repo.Enabled && !isoPathDefined {
			addDockerRepoOn(kubeNode)
		}
		isDockerInstalled, installedDockerVer := os.PackageInstalledOn("docker-ce", kubeNode.IP)
		isDockerCliInstalled, installedDockerCliVer := os.PackageInstalledOn("docker-ce-cli", kubeNode.IP)
		installationNeeded := false
		differentDockerVer := false
		if (isDockerInstalled && !strings.Contains(installedDockerVer, DockerVersion)) ||
			(isDockerCliInstalled && !strings.Contains(installedDockerCliVer, DockerVersion)) {
			differentDockerVer = true
			util.PrintWarning(fmt.Sprintf("Different version (\"%s\") docker packages found on \"%s\". "+
				"Desired version: \"%s\"", installedDockerVer, kubeNode.Hostname, DockerVersion))
		}
		if DockerPrune || differentDockerVer {
			os.RemovePackage("docker-ce-cli", kubeNode.IP)
			os.RemovePackage("docker-ce", kubeNode.IP)
			// unofficial docker packages
			os.RemovePackage("docker.io", kubeNode.IP)
			os.RemovePackage("docker-doc", kubeNode.IP)
			os.RemovePackage("docker-compose", kubeNode.IP)
			os.RemovePackage("podman-docker", kubeNode.IP)
			// already bundled packages
			os.RemovePackage("containerd", kubeNode.IP)
			os.RemovePackage("containerd.io", kubeNode.IP)
			os.RemovePackage("runc", kubeNode.IP)
			// extras
			os.RemovePackage("docker-ce-rootless-extras", kubeNode.IP)
			os.RemovePackage("docker-buildx-plugin", kubeNode.IP)
			os.RemovePackage("docker-compose-plugin", kubeNode.IP)
			os.RemovePackage("docker-scan-plugin", kubeNode.IP)
			installationNeeded = true
		} else {
			dockerRunning := os.RunCommandOn("systemctl show --property ActiveState docker | cut -d= -f2 | xargs",
				kubeNode.IP, true)
			if dockerRunning != "active" {
				installationNeeded = true
			} else {
				os.RunCommandOn("sudo service docker stop", kubeNode.IP, true)
				createDockerDaemonCfgOn(kubeNode.IP)
				os.ChangeServiceStatus("docker", "restart", 10, kubeNode.IP)
			}
		}
		if installationNeeded || !isDockerInstalled || !isDockerCliInstalled {
			if DockerPrune {
				util.StartSpinner(fmt.Sprintf("Removing \"/var/lib/docker\" folder on \"%s\"", kubeNode.Hostname))
				os.RunCommandOn("sudo rm -rf /var/lib/docker", kubeNode.IP, true)
				util.StopSpinner("", logsymbols.Success)
				util.StartSpinner(fmt.Sprintf("Removing \"/var/lib/containerd\" folder on \"%s\"", kubeNode.Hostname))
				os.RunCommandOn("sudo rm -rf /var/lib/containerd", kubeNode.IP, true)
				util.StopSpinner("", logsymbols.Success)
			}
			os.RunCommandOn("sudo rm -rf /etc/docker/*", kubeNode.IP, true)
			// todo install from packages https://docs.docker.com/engine/install/ubuntu/
			dockerPackages := fmt.Sprintf("docker-ce=%s docker-ce-cli=%s", DockerVersion, DockerVersion)
			if ContainerdVersion != DefaultContainerdVersion {
				// fixme downgrade check
				dockerPackages = fmt.Sprintf("containerd.io=%s %s", ContainerdVersion, dockerPackages)
			}
			os.InstallPackageNoStart(dockerPackages, kubeNode.IP)
			createDockerDaemonCfgOn(kubeNode.IP)
			os.ChangeServiceStatus("docker", "restart", 10, kubeNode.IP)
		} else {
			fmt.Printf("Required docker packages with version \"%s\" already installed on \"%s\"\n",
				DockerVersion, kubeNode.Hostname)
		}
		os.RunCommandOn("sudo groupadd docker -f", kubeNode.IP, true)
		os.RunCommandOn("sudo gpasswd -a $USER docker", kubeNode.IP, true)
		os.RunCommandOn("newgrp docker", kubeNode.IP, true)
		os.RunCommandOn("sudo chown $(id -u):$(id -g) $HOME/.docker/config.json || true", kubeNode.IP, true)
	}
}
func installContainerd(nodes model.KubeNodes) {
	for _, kubeNode := range nodes.Nodes {
		os.InstallPackage("containerd.io", kubeNode.IP)
		kubeSemVer, _ := version.NewVersion(KubeVersion)
		kube124Ver, _ := version.NewVersion("1.24")
		if kubeSemVer.GreaterThanOrEqual(kube124Ver) {
			os.RunCommandOn("sudo rm -rf /etc/containerd_bak", kubeNode.IP, true)
			os.RunCommandOn("sudo mkdir -p /etc/containerd && sudo mv /etc/containerd /etc/containerd_bak", kubeNode.IP, true)
			os.RunCommandOn("sudo mkdir -p /etc/containerd", kubeNode.IP, true)
			os.RunCommandOn("sudo containerd config default | sudo tee /etc/containerd/config.toml",
				kubeNode.IP, true)
			os.RunCommandOn("sudo sed -i 's/            SystemdCgroup = false/            SystemdCgroup = true/' "+
				"/etc/containerd/config.toml",
				kubeNode.IP, true)
			if len(cfg.DeploymentCfg.Docker.Daemon.InsecureRegistries) > 0 {
				os.RunCommandOn("sudo sed -i 's/config_path = \"\"/config_path = \"\\/etc\\/containerd\\/certs.d\"/g' "+
					"/etc/containerd/config.toml", kubeNode.IP, true)
			}
			for _, inReg := range cfg.DeploymentCfg.Docker.Daemon.InsecureRegistries {
				dir := fmt.Sprintf("/etc/containerd/certs.d/%s", inReg)
				os.RunCommandOn(fmt.Sprintf("sudo mkdir -p %s", dir), kubeNode.IP, true)
				os.RunCommandOn(fmt.Sprintf("echo '[host.\"http://%s\"]' | "+
					"sudo tee %s/hosts.toml", inReg, dir), kubeNode.IP, true)
				os.RunCommandOn(fmt.Sprintf("echo '  capabilities = [\"pull\", \"resolve\", \"push\"]' | "+
					"sudo tee -a %s/hosts.toml", dir), kubeNode.IP, true)
				os.RunCommandOn(fmt.Sprintf("echo '  skip_verify = true' | "+
					"sudo tee -a %s/hosts.toml", dir), kubeNode.IP, true)
			}
			setContainerdSandbox(kubeNode.IP)
			os.RunCommandOn("sudo systemctl restart containerd", kubeNode.IP, true)
			time.Sleep(5 * time.Second)
		} else if setContainerdSandbox(kubeNode.IP) {
			os.RunCommandOn("sudo systemctl restart containerd || true", kubeNode.IP, true)
		}
	}
}

func createDockerDaemonCfgOn(ip net.IP) {
	os.CreateFile(cfg.DeploymentCfg.Docker.Daemon.MarshallJson(),
		fmt.Sprintf("%s/daemon.json", path.GetTKubeTmpDir(ip)), ip)
	os.RunCommandOn(fmt.Sprintf("sudo mkdir -p /etc/docker && sudo mv %s/daemon.json /etc/docker/",
		path.GetTKubeTmpDir(ip)), ip, true)
}

func retireOnlinePackageLists(ip net.IP) {
	if os.InstallerType == os.Apt {
		os.RunCommandOn("sudo sh -c 'rm -f /etc/apt/sources.list.d/kubernetes* /etc/apt/sources.list.d/docker*'", ip, true)
		os.RunCommandOn("sudo sh -c 'if [ -f /etc/apt/sources.list.d/original.list ]; then "+
			"mv /etc/apt/sources.list.d/original.list /etc/apt/sources.list.d/original.list.backup; fi'", ip, true)
		repoFiles := os.RunCommandOn("sudo find /etc/apt/ -type f \\( -name \"sources.list\" "+
			"-o -name \"*ubuntu*.sources\" -o -name \"*ubuntu*.list\" \\) ! -name \"*.backup\"", ip, true)
		for _, filePath := range strings.Split(strings.TrimSuffix(repoFiles, "\n"), "\n") {
			filePath = strings.TrimSpace(filePath)
			if filePath == "" || strings.HasSuffix(filePath, ".backup") {
				continue
			}
			os.RunCommandOn(fmt.Sprintf("sudo mv %s %s.backup", filePath, filePath), ip, true)
		}
		return
	}
	if os.InstallerType == os.Yum || os.InstallerType == os.Dnf {
		os.RunCommandOn("sudo sh -c 'rm -f /etc/yum.repos.d/kubernetes*.repo /etc/yum.repos.d/docker*.repo'", ip, true)
	}
}

// alignNodeClocks pulls nodes that are more than 5s behind the fastest node
// forward to that clock. No NTP package is installed; offline nodes have nothing
// to sync with. A node that is ahead is left alone so a slow VM does not drag
// the others backward.
func alignNodeClocks(nodes model.KubeNodes) {
	if len(nodes.Nodes) == 0 {
		return
	}
	type sample struct {
		node  model.KubeNode
		epoch int64
	}
	samples := make([]sample, 0, len(nodes.Nodes))
	var fastest sample
	for i, node := range nodes.Nodes {
		out := strings.TrimSpace(os.RunCommandOn("date +%s", node.IP, true))
		epoch, err := strconv.ParseInt(out, 10, 64)
		if err != nil {
			os.Exit(fmt.Sprintf("could not read clock on %s (%q)", node.Hostname, out), 1)
		}
		s := sample{node, epoch}
		samples = append(samples, s)
		if i == 0 || epoch > fastest.epoch {
			fastest = s
		}
	}
	const maxSkew int64 = 5
	var adjusted []string
	for _, s := range samples {
		behind := fastest.epoch - s.epoch
		if behind <= maxSkew {
			continue
		}
		util.StartSpinner(fmt.Sprintf("Clock on %s is %ds behind %s; moving it forward",
			s.node.Hostname, behind, fastest.node.Hostname))
		os.RunCommandOn("sudo timedatectl set-ntp false || true", s.node.IP, true)
		os.RunCommandOn(fmt.Sprintf("sudo date -s @%d", fastest.epoch), s.node.IP, true)
		os.RunCommandOn("sudo hwclock --systohc || true", s.node.IP, true)
		util.StopSpinner("", logsymbols.Success)
		adjusted = append(adjusted, s.node.Hostname)
	}
	if len(adjusted) == 0 {
		fmt.Printf("Node clocks are within %ds\n", maxSkew)
		return
	}
	refOut := strings.TrimSpace(os.RunCommandOn("date +%s", fastest.node.IP, true))
	ref, err := strconv.ParseInt(refOut, 10, 64)
	if err != nil {
		os.Exit(fmt.Sprintf("could not re-read clock on %s", fastest.node.Hostname), 1)
	}
	var still []string
	for _, s := range samples {
		out := strings.TrimSpace(os.RunCommandOn("date +%s", s.node.IP, true))
		epoch, parseErr := strconv.ParseInt(out, 10, 64)
		if parseErr != nil {
			still = append(still, s.node.Hostname)
			continue
		}
		delta := ref - epoch
		if delta < 0 {
			delta = -delta
		}
		if delta > maxSkew {
			still = append(still, fmt.Sprintf("%s (%ds)", s.node.Hostname, delta))
		}
	}
	if len(still) > 0 {
		os.Exit("clocks still differ after alignment: "+strings.Join(still, ", ")+
			". Sync the VM clocks from the hypervisor. tkube does not install NTP", 1)
	}
}

func setContainerdSandbox(ip net.IP) bool {
	exists := strings.TrimSpace(os.RunCommandOn(
		"if sudo test -f /etc/containerd/config.toml; then echo yes; else echo no; fi", ip, true))
	if exists != "yes" {
		return false
	}
	ref := fmt.Sprintf("%s/%s", cfg.DeploymentCfg.Kubernetes.ImageRegistry,
		cfg.DeploymentCfg.Containerd.Cri.SandboxImage)
	for _, key := range []string{"sandbox_image", "sandbox"} {
		os.RunCommandOn(fmt.Sprintf(
			"sudo sed -i -r 's|^([[:space:]]*%s[[:space:]]*=[[:space:]]*).*|\\1\"%s\"|' /etc/containerd/config.toml",
			key, ref), ip, true)
	}
	return true
}

func installCriAndNerdctl(nodes model.KubeNodes) {
	criVer := crictlRelease(KubeVersion)
	criURL := fmt.Sprintf("https://github.com/kubernetes-sigs/cri-tools/releases/download/v%s/crictl-v%s-linux-amd64.tar.gz",
		criVer, criVer)
	nerdURL := fmt.Sprintf("https://github.com/containerd/nerdctl/releases/download/v%s/nerdctl-%s-linux-amd64.tar.gz",
		constant.DefaultNerdctlVersion, constant.DefaultNerdctlVersion)
	crictlYAML := "runtime-endpoint: unix:///run/containerd/containerd.sock\n" +
		"image-endpoint: unix:///run/containerd/containerd.sock\n" +
		"timeout: 2\n" +
		"debug: false\n"
	for _, node := range nodes.Nodes {
		os.CreateFile([]byte(crictlYAML), "/etc/crictl.yaml", node.IP)
		installHostBinary(node, "crictl", "crictl", criURL)
		installHostBinary(node, "nerdctl", "nerdctl", nerdURL)
	}
}

func crictlRelease(kubeVersion string) string {
	parsed, err := version.NewVersion(kubeVersion)
	if err != nil {
		return kubeVersion
	}
	segments := parsed.Segments()
	if len(segments) == 0 {
		return kubeVersion
	}
	major := segments[0]
	minor := 0
	if len(segments) > 1 {
		minor = segments[1]
	}
	return fmt.Sprintf("%d.%d.0", major, minor)
}

func installHostBinary(node model.KubeNode, isoDir, binName, downloadURL string) {
	if IsoPath != "" {
		src := fmt.Sprintf("%s/%s/%s", constant.IsoMountDir, isoDir, binName)
		if !os.IsFileExistsOn("", src, node.IP) {
			os.Exit(fmt.Sprintf("%s not found at %s. Rebuild the iso; offline install does not download it",
				binName, src), 1)
		}
		util.StartSpinner(fmt.Sprintf("Installing %s from iso on \"%s\"", binName, node.Hostname))
		os.RunCommandOn(fmt.Sprintf("sudo cp %s /usr/bin/%s && sudo chmod 755 /usr/bin/%s",
			src, binName, binName), node.IP, true)
		util.StopSpinner("", logsymbols.Success)
		return
	}
	tmp := path.GetTKubeTmpDir(node.IP)
	archive := fmt.Sprintf("%s/%s.tar.gz", tmp, binName)
	util.StartSpinner(fmt.Sprintf("Downloading %s on \"%s\"", binName, node.Hostname))
	os.RunCommandOn(fmt.Sprintf("wget -qO %s %s", archive, downloadURL), node.IP, true)
	os.RunCommandOn(fmt.Sprintf("tar -xzf %s -C %s", archive, tmp), node.IP, true)
	os.RunCommandOn(fmt.Sprintf("sudo cp %s/%s /usr/bin/%s && sudo chmod 755 /usr/bin/%s",
		tmp, binName, binName, binName), node.IP, true)
	util.StopSpinner("", logsymbols.Success)
}

func requireIsoArchive(ip net.IP, isoSubdir, fileName, tool string) string {
	dir := fmt.Sprintf("%s/%s", constant.IsoMountDir, isoSubdir)
	exact := fmt.Sprintf("%s/%s", dir, fileName)
	if os.IsFileExistsOn("", exact, ip) {
		return fileName
	}
	listed := strings.TrimSpace(os.RunCommandOn(
		fmt.Sprintf("sudo sh -c 'ls -1 %s/*.tar.gz 2>/dev/null || true'", dir), ip, true))
	if listed == "" {
		os.Exit(fmt.Sprintf(
			"%s archive not found under %s. Rebuild the iso; offline install does not download it",
			tool, dir), 1)
	}
	line := listed
	if i := strings.Index(line, "\n"); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSpace(line)
	return line[strings.LastIndex(line, "/")+1:]
}

func stageMasterArchives(masters []model.KubeNode, isoSubdir, fileName, downloadURL, tool string, skip []string) string {
	var pending []model.KubeNode
	for _, node := range masters {
		if slices.Contains(skip, node.IP.String()) {
			continue
		}
		pending = append(pending, node)
	}
	if len(pending) == 0 {
		return fileName
	}
	if IsoPath != "" {
		fileName = requireIsoArchive(masters[0].IP, isoSubdir, fileName, tool)
		for _, node := range pending {
			copyIsoArchive(node, isoSubdir, fileName)
		}
		return fileName
	}
	cached := false
	for _, node := range pending {
		tmp := path.GetTKubeTmpDir(node.IP)
		util.StartSpinner(fmt.Sprintf("Downloading \"%s\" to %s", fileName, node.IP))
		os.RunCommandOn(fmt.Sprintf("wget -nc -P %s %s", tmp, downloadURL), node.IP, true)
		if !cached {
			os.RunCommandOn(fmt.Sprintf("sudo cp %s/%s %s/", tmp, fileName, path.GetTKubeResourcesDir()), node.IP, true)
			cached = true
		}
		util.StopSpinner("", logsymbols.Success)
	}
	return fileName
}

func copyIsoArchive(node model.KubeNode, isoSubdir, fileName string) {
	tmp := path.GetTKubeTmpDir(node.IP)
	src := fmt.Sprintf("%s/%s/%s", constant.IsoMountDir, isoSubdir, fileName)
	util.StartSpinner(fmt.Sprintf("Copying \"%s\" from iso on \"%s\"", fileName, node.Hostname))
	os.RunCommandOn(fmt.Sprintf("mkdir -p %s && sudo cp %s %s/%s", tmp, src, tmp, fileName), node.IP, true)
	util.StopSpinner("", logsymbols.Success)
}

func removeKubePackagesIfNecessary(nodes model.KubeNodes) map[string]bool {
	repo := cfg.DeploymentCfg.Kubernetes.Repo
	installationRequired := make(map[string]bool)
	for _, kubeNode := range nodes.Nodes {
		isoPathDefined := IsoPath != ""
		if isoPathDefined {
			log.Debugf("Skipping to add kube repo on %s. Because iso repo defined.", kubeNode.IP.String())
		}
		if repo.Enabled && !isoPathDefined {
			util.StartSpinner("Adding kubernetes repo")
			var repoName string
			if strings.Contains(repo.Address, "{version}") {
				repoName = fmt.Sprintf("%s-%s", repo.ShortName(), util.GetMajorVersion(KubeVersion))
			} else {
				repoName = repo.ShortName()
			}
			keyPath := os.AddGpgKey(strings.ReplaceAll(repo.Key, "{version}", util.GetMajorVersion(KubeVersion)),
				repoName, kubeNode.IP)
			os.AddRepository(repo.Name, repo.ShortName(), repoName,
				strings.ReplaceAll(repo.Address, "{version}", util.GetMajorVersion(KubeVersion)), keyPath, kubeNode.IP)
			util.StopSpinner("", logsymbols.Success)
			os.UpdateRepos(kubeNode.IP)
		}
		isKubeletInstalled, installedKubeletVer := os.PackageInstalledOn("kubelet", kubeNode.IP)
		isKubectlInstalled, installedKubectlVer := os.PackageInstalledOn("kubectl", kubeNode.IP)
		isKubeadmInstalled, installedKubeadmVer := os.PackageInstalledOn("kubeadm", kubeNode.IP)
		if isKubeadmInstalled {
			util.StartSpinner(fmt.Sprintf("Resetting kubernetes on \"%s\"", kubeNode.Hostname))
			os.RunCommandOn("sudo systemctl stop kubelet || true", kubeNode.IP, true)
			// kubeadm needs the running CRI to remove the previous pod sandboxes.
			os.RunCommandOn("if systemctl cat containerd.service >/dev/null 2>&1; then sudo systemctl start containerd; fi", kubeNode.IP, true)
			os.RunCommandOn("sudo kubeadm reset -f", kubeNode.IP, true)
			if kubeNode.KubeType == "master" {
				listener := os.RunCommandOn("sudo ss -H -lntp 'sport = :6443'", kubeNode.IP, true)
				if strings.TrimSpace(listener) != "" {
					os.Exit(fmt.Sprintf("Port 6443 is still in use on %s after kubeadm reset: %s", kubeNode.Hostname, listener), 1)
				}
			}
			util.StopSpinner("", logsymbols.Success)
		}
		os.RunCommandOn("sudo rm -rf /etc/kubernetes", kubeNode.IP, true)
		os.RunCommandOn("sudo rm -rf /etc/cni/net.d", kubeNode.IP, true)
		os.RunCommandOn("sudo rm -rf /var/lib/cni", kubeNode.IP, true)
		// todo check ipvsadm exist, run "ipvsadm --clear"
		os.RunCommandOn("sudo rm -rf $HOME/.kube", kubeNode.IP, true)
		if isKubeletInstalled {
			os.RunCommandOn("sudo service kubelet stop || true", kubeNode.IP, true)
		}
		os.RunCommandOn("sudo rm -rf /var/lib/kubelet", kubeNode.IP, true)
		removeKubePackages := false
		if (isKubeletInstalled && !strings.HasPrefix(installedKubeletVer, KubeVersion)) ||
			(isKubectlInstalled && !strings.HasPrefix(installedKubectlVer, KubeVersion)) ||
			(isKubeadmInstalled && !strings.HasPrefix(installedKubeadmVer, KubeVersion)) {
			util.PrintWarning(fmt.Sprintf("Different version (\"%s\") kube packages found on \"%s\". "+
				"Desired version: \"%s\"", installedKubeadmVer, kubeNode.Hostname, KubeVersion))
			os.RemovePackage("kubeadm", kubeNode.IP)
			os.RemovePackage("kubectl", kubeNode.IP)
			os.RemovePackage("kubelet", kubeNode.IP)
			removeKubePackages = true
		}
		if removeKubePackages || !isKubeletInstalled || !isKubectlInstalled || !isKubeadmInstalled {
			installationRequired[kubeNode.IP.String()] = true
		} else {
			installationRequired[kubeNode.IP.String()] = false
		}
	}
	return installationRequired
}

func installKubePackages(nodes model.KubeNodes, installationRequired map[string]bool) {
	for _, kubeNode := range nodes.Nodes {
		if installationRequired[kubeNode.IP.String()] {
			os.InstallPackage(fmt.Sprintf("kubelet=%s kubectl=%s kubeadm=%s", KubeVersion, KubeVersion, KubeVersion),
				kubeNode.IP)
			for _, pkg := range []string{"kubectl", "kubelet", "kubeadm"} {
				os.LockPackageVersion(pkg, kubeNode.IP)
			}
			if cfg.DeploymentCfg.Kubernetes.BashCompletion {
				os.CreateBashCompletion("kubectl", kubeNode.IP)
			}
		} else {
			fmt.Printf("Required kubernetes packages with version \"%s-00\" already installed on \"%s\"\n",
				KubeVersion, kubeNode.Hostname)
		}
	}
}

func generateAndDistributeKubeAndEtcdCerts(nodes model.KubeNodes, masterRecovery bool) {
	if !nodes.IncludeMaster() {
		return
	}
	var caCert []byte
	var caKey []byte
	var etcdCert []byte
	var etcdKey []byte
	var err error
	if masterRecovery {
		etcdRecoveryCertsDir := path.GetTKubeEtcdRecoveryCertsDir()
		recCaCrtPath := fmt.Sprintf("%s", etcdRecoveryCertsDir+"/ca.crt")
		caCert, err = os.ReadFile(recCaCrtPath, nodes.Nodes[0].IP)
		if err != nil {
			os.Exit(fmt.Sprintf("Error occurred while reading \"%s\" file", recCaCrtPath), 1)
		}
		recCaKeyPath := fmt.Sprintf("%s", etcdRecoveryCertsDir+"/ca.key")
		caKey, err = os.ReadFile(recCaKeyPath, nodes.Nodes[0].IP)
		if err != nil {
			os.Exit(fmt.Sprintf("Error occurred while reading \"%s\" file", recCaKeyPath), 1)
		}
		recEtcdCrtPath := fmt.Sprintf("%s", etcdRecoveryCertsDir+"/apiserver-etcd-client.crt")
		etcdCert, err = os.ReadFile(recEtcdCrtPath, nodes.Nodes[0].IP)
		if err != nil {
			os.Exit(fmt.Sprintf("Error occurred while reading \"%s\" file", recEtcdCrtPath), 1)
		}
		recEtcdKeyPath := fmt.Sprintf("%s", etcdRecoveryCertsDir+"/apiserver-etcd-client.key")
		etcdKey, err = os.ReadFile(recEtcdKeyPath, nodes.Nodes[0].IP)
		if err != nil {
			os.Exit(fmt.Sprintf("Error occurred while reading \"%s\" file", recEtcdKeyPath), 1)
		}
	} else {
		util.StartSpinner("Generating kube and etcd certs")
		caCert, _, caKey, err = cfssl.New(model.DefaultKubernetesCSR())
		if err != nil {
			os.Exit(err.Error(), 1)
		}
		etcdCert, _, etcdKey, err = createEtcdCerts(caCert, caKey)
		if err != nil {
			os.Exit(err.Error(), 1)
		}
	}
	// config sh
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		os.RunCommandOn(fmt.Sprintf("sudo mkdir -p %s", constant.EtcdPkiFolder), kubeNode.IP, true)
		os.CreateFile(caCert, constant.EtcdCaCertPath, kubeNode.IP)
		os.CreateFile(caKey, constant.EtcdCaKeyPath, kubeNode.IP)
		os.CreateFile(etcdKey, constant.EtcdClientKeyPath, kubeNode.IP)
		os.CreateFile(etcdCert, constant.EtcdClientCertPath, kubeNode.IP)
	}
	util.StopSpinner("", logsymbols.Success)
}

func Validator(req *csr.CertificateRequest) error {
	return nil
}

func createEtcdCerts(caCert []byte, caKey []byte) (cert, csrPEM, key []byte, err error) {
	etcdCsr := model.DefaultEtcdCSR(cfg.DeploymentCfg.GetMasterKubeNodeIPs())
	var csrBytes []byte
	g := &csr.Generator{Validator: Validator}
	csrBytes, key, err = g.ProcessRequest(etcdCsr)
	if err != nil {
		return nil, nil, nil, err
	}
	parsedCa, err := helpers.ParseCertificatePEM(caCert)
	if err != nil {
		return nil, nil, nil, err
	}
	parsedPK, err := helpers.ParsePrivateKeyPEM(caKey)
	if err != nil {
		return nil, nil, nil, err
	}
	s, err := signerl.NewSigner(parsedPK, parsedCa, signer.DefaultSigAlgo(parsedPK), model.DefaultKubernetesCA())
	if err != nil {
		return nil, nil, nil, err
	}
	signReq := signer.SignRequest{
		Request: string(csrBytes),
		Profile: "kubernetes",
	}
	cert, err = s.Sign(signReq)
	if err != nil {
		return nil, nil, nil, err
	}
	return cert, csrBytes, key, err
}

func installEtcd(nodes model.KubeNodes) {
	if !nodes.IncludeMaster() {
		return
	}
	// download and distribute compressed etcd file
	var err error
	etcdUrl = cfg.DeploymentCfg.GetEtcdExactUrl(EtcdVersion)
	etcdCompressedFile = etcdUrl[strings.LastIndex(etcdUrl, "/")+1:]
	var skipInstallEtcd []string
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		etcdExists := os.CommandExists("etcd")
		etcdCtlExists := os.CommandExists("etcdctl")
		if etcdExists && etcdCtlExists {
			installedEtcdVersion := os.RunCommandOn("etcd --version | head -1 | cut -d: -f2 | xargs", kubeNode.IP, true)
			if installedEtcdVersion == EtcdVersion {
				skipInstallEtcd = append(skipInstallEtcd, kubeNode.IP.String())
				fmt.Printf("etcd with \"%s\" version already installed on \"%s\"\n", EtcdVersion, kubeNode.Hostname)
			}
		}
	}
	etcdCompressedFile = stageMasterArchives(nodes.GetMasterKubeNodes(), "etcd", etcdCompressedFile, etcdUrl,
		"etcd", skipInstallEtcd)

	// install etcd
	extractedEtcdFolder := strings.ReplaceAll(etcdCompressedFile, ".tar.gz", "")
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		os.AppendLineOn("ETCDCTL_API=3", "/etc/environment", true, kubeNode.IP)
		os.RunCommandOn("sudo service etcd stop || true", kubeNode.IP, true)
		if !slices.Contains(skipInstallEtcd, kubeNode.IP.String()) {
			prevEtcdPath := os.RunCommandOn("which etcd || true", kubeNode.IP, true)
			if prevEtcdPath != "" {
				os.RunCommandOn(fmt.Sprintf("sudo rm -rf %s", prevEtcdPath), kubeNode.IP, true)
			}
			prevEtcdCtlPath := os.RunCommandOn("which etcdctl || true", kubeNode.IP, true)
			if prevEtcdCtlPath != "" {
				os.RunCommandOn(fmt.Sprintf("sudo rm -rf %s", prevEtcdCtlPath), kubeNode.IP, true)
			}
		}
		os.RunCommandOn("sudo rm -rf /var/lib/etcd", kubeNode.IP, true)
	}
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		if slices.Contains(skipInstallEtcd, kubeNode.IP.String()) {
			continue
		}
		util.StartSpinner(fmt.Sprintf("Installing etcd-%s on \"%s\"", EtcdVersion, kubeNode.Hostname))
		tmpDir := path.GetTKubeTmpDir(kubeNode.IP)
		os.RunCommandOn(fmt.Sprintf("tar -zxvf %s/%s -C %s", tmpDir, etcdCompressedFile, tmpDir), kubeNode.IP, true)
		os.RunCommandOn(fmt.Sprintf("sudo cp %s/%s/etcd* /usr/bin/", tmpDir, extractedEtcdFolder),
			kubeNode.IP, true)
		os.RunCommandOn("sudo chmod +x /usr/bin/etcd*", kubeNode.IP, true)
		util.StopSpinner("", logsymbols.Success)
	}

	// start etcd
	var etcdSvcCfgBytes []byte
	etcdSvcCfgBytes, err = f.ReadFile("resources/etcd.service")
	if err != nil {
		os.Exit(err.Error(), 1)
	}
	var clusterAddresses []string
	for _, k := range cfg.DeploymentCfg.GetMasterKubeNodes() {
		clusterAddresses = append(clusterAddresses, fmt.Sprintf("%s=https://%s:2380", k.Hostname, k.IP))
	}
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		util.StartSpinner(fmt.Sprintf("Starting etcd service on \"%s\"", kubeNode.Hostname))
		os.RunCommandOn("sudo mkdir -p /var/lib/etcd", kubeNode.IP, true)
		etcdSvcCfg := string(etcdSvcCfgBytes)
		etcdSvcCfg = strings.ReplaceAll(etcdSvcCfg, "${HOST_IP}", kubeNode.IP.String())
		etcdSvcCfg = strings.ReplaceAll(etcdSvcCfg, "${HOSTNAME}", kubeNode.Hostname)
		etcdSvcCfg = strings.ReplaceAll(etcdSvcCfg, "\\\n", "")
		etcdSvcCfg = strings.ReplaceAll(etcdSvcCfg, "${CLUSTER_ADDRESSES}", strings.Join(clusterAddresses, ","))
		os.CreateFile([]byte(etcdSvcCfg), fmt.Sprintf("%s/etcd.service", path.GetTKubeTmpDir(kubeNode.IP)), kubeNode.IP)
		os.RunCommandOn(fmt.Sprintf("sudo mv %s/etcd.service /etc/systemd/system", path.GetTKubeTmpDir(kubeNode.IP)),
			kubeNode.IP, true)
		os.RunCommandOn("sudo systemctl daemon-reload", kubeNode.IP, true)
		os.RunCommandOn("sudo systemctl enable etcd", kubeNode.IP, true)
		os.RunCommandOn("sudo systemctl start --no-block etcd", kubeNode.IP, true)
		util.StopSpinner("", logsymbols.Success)
	}

	// check etcd running well
	util.StartSpinner("Checking etcd service running well on master nodes")
	time.Sleep(5 * time.Second)
	var endpoints []string
	for _, k := range cfg.DeploymentCfg.GetMasterKubeNodes() {
		endpoints = append(endpoints, fmt.Sprintf("https://%s:2379", k.IP))
	}
	allEtcdStarted := false
	retry := 5
	for !allEtcdStarted && retry > 0 {
		output := os.RunCommandOn(fmt.Sprintf("sudo etcdctl --endpoints=%s --cacert=%s --cert=%s --key=%s member list",
			strings.Join(endpoints, ","), constant.EtcdCaCertPath, constant.EtcdClientCertPath,
			constant.EtcdClientKeyPath), nodes.Nodes[0].IP, true)
		var notStarted []string
		for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
			fields := strings.Split(line, ", ")
			name := fields[2]
			if fields[1] != "started" {
				notStarted = append(notStarted, name)
			}
		}
		if len(notStarted) == 0 {
			allEtcdStarted = true
		} else {
			retry--
			if retry > 0 {
				util.UpdateSpinner(fmt.Sprintf("Waiting etcd to be \"started\" on %s", strings.Join(notStarted, ", ")))
				time.Sleep(5 * time.Second)
			} else {
				os.Exit("", 1)
			}
		}
	}
	util.StopSpinner("", logsymbols.Success)
}

func getHelmVersion() string {
	if HelmVersion != "" {
		return HelmVersion
	}
	if cfg.DeploymentCfg.Helm.Version != "" {
		return cfg.DeploymentCfg.Helm.Version
	}
	return DefaultHelmVersion
}

func installHelm(nodes model.KubeNodes) {
	if !nodes.IncludeMaster() {
		return
	}
	HelmVersion = getHelmVersion()
	// download and distribute compressed helm file
	helmUrl = cfg.DeploymentCfg.GetHelmExactUrl(HelmVersion)
	helmCompressedFile = helmUrl[strings.LastIndex(helmUrl, "/")+1:]
	var skipInstallHelm []string
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		helmExists := os.CommandExists("helm")
		if helmExists {
			installedHelmVersion := os.RunCommandOn("helm version --short | cut -d+ -f1 | cut -dv -f2 | xargs",
				kubeNode.IP, true)
			if installedHelmVersion == HelmVersion {
				skipInstallHelm = append(skipInstallHelm, kubeNode.IP.String())
				fmt.Printf("helm with \"%s\" version already installed on \"%s\"\n", HelmVersion, kubeNode.Hostname)
			}
		}
	}
	helmCompressedFile = stageMasterArchives(nodes.GetMasterKubeNodes(), "helm", helmCompressedFile, helmUrl,
		"helm", skipInstallHelm)

	// install helm
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		if slices.Contains(skipInstallHelm, kubeNode.IP.String()) {
			continue
		}
		util.StartSpinner(fmt.Sprintf("Installing helm-%s on \"%s\"", HelmVersion, kubeNode.Hostname))
		prevHelmPath := os.RunCommandOn("which helm || true", kubeNode.IP, true)
		if prevHelmPath != "" {
			os.RunCommandOn(fmt.Sprintf("sudo rm -rf %s", prevHelmPath), kubeNode.IP, true)
		}
		tmpDir := path.GetTKubeTmpDir(kubeNode.IP)
		os.RunCommandOn(fmt.Sprintf("tar -zxvf %s/%s -C %s", tmpDir, helmCompressedFile, tmpDir), kubeNode.IP, true)
		os.RunCommandOn(fmt.Sprintf("sudo cp %s/linux-amd64/helm /usr/bin/", tmpDir), kubeNode.IP, true)
		os.RunCommandOn("sudo chmod +x /usr/bin/helm", kubeNode.IP, true)
		os.CreateBashCompletion("helm", kubeNode.IP)
		util.StopSpinner("", logsymbols.Success)
	}
}

func getHelmfileVersion() string {
	if HelmfileVersion != "" {
		return HelmfileVersion
	}
	if cfg.DeploymentCfg.Helmfile.Version != "" {
		return cfg.DeploymentCfg.Helmfile.Version
	}
	return DefaultHelmfileVersion
}

func installHelmfile(nodes model.KubeNodes) {
	if !nodes.IncludeMaster() {
		return
	}
	HelmfileVersion = getHelmfileVersion()
	// download and distribute compressed helmfile file
	helmfileUrl = cfg.DeploymentCfg.GetHelmfileExactUrl(HelmfileVersion)
	helmfileCompressedFile = helmfileUrl[strings.LastIndex(helmfileUrl, "/")+1:]
	var skipInstallHelmfile []string
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		helmExists := os.CommandExists("helmfile")
		if helmExists {
			installedHelmfileVersion := os.RunCommandOn("helmfile version -o short 2>/dev/null || true",
				kubeNode.IP, true)
			if installedHelmfileVersion == HelmfileVersion {
				skipInstallHelmfile = append(skipInstallHelmfile, kubeNode.IP.String())
				fmt.Printf("helmfile with \"%s\" version already installed on \"%s\"\n", HelmfileVersion, kubeNode.Hostname)
			}
		}
	}
	helmfileCompressedFile = stageMasterArchives(nodes.GetMasterKubeNodes(), "helmfile", helmfileCompressedFile,
		helmfileUrl, "helmfile", skipInstallHelmfile)

	// install helmfile
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		if slices.Contains(skipInstallHelmfile, kubeNode.IP.String()) {
			continue
		}
		util.StartSpinner(fmt.Sprintf("Installing helmfile-%s on \"%s\"", HelmfileVersion, kubeNode.Hostname))
		prevHelmfilePath := os.RunCommandOn("which helmfile || true", kubeNode.IP, true)
		if prevHelmfilePath != "" {
			os.RunCommandOn(fmt.Sprintf("sudo rm -rf %s", prevHelmfilePath), kubeNode.IP, true)
		}
		tmpDir := path.GetTKubeTmpDir(kubeNode.IP)
		os.RunCommandOn(fmt.Sprintf("tar -zxvf %s/%s -C %s", tmpDir, helmfileCompressedFile, tmpDir), kubeNode.IP, true)
		os.RunCommandOn(fmt.Sprintf("sudo cp %s/helmfile /usr/bin/", tmpDir), kubeNode.IP, true)
		os.RunCommandOn("sudo chmod +x /usr/bin/helmfile", kubeNode.IP, true)
		os.CreateBashCompletion("helmfile", kubeNode.IP)
		util.StopSpinner("", logsymbols.Success)
	}
}

func installHelmPlugins(nodes model.KubeNodes) {
	if !nodes.IncludeMaster() {
		return
	}
	if IsoPath != "" {
		src := fmt.Sprintf("%s/helm/plugins", constant.IsoMountDir)
		if !os.IsFolderExists(src) {
			util.PrintWarning(fmt.Sprintf("helm/plugins folder not found on \"%s\". "+
				"Skipping plugin installation.", constant.IsoFilesFolder))
			return
		}
		for _, kubeNode := range nodes.GetMasterKubeNodes() {
			helmHome := os.RunCommandOn("helm env HELM_DATA_HOME", kubeNode.IP, true)
			os.RunCommandOn(fmt.Sprintf("sudo rm -rf %s/plugins", helmHome), kubeNode.IP, true)
			os.RunCommandOn(fmt.Sprintf("mkdir -p %s/plugins", helmHome), kubeNode.IP, true)
			os.RunCommandOn(fmt.Sprintf("cp -r %s/helm/plugins %s", constant.IsoMountDir, helmHome), kubeNode.IP, true)
		}
		return
	}
	for _, kubeNode := range nodes.GetMasterKubeNodes() {
		util.StartSpinner(fmt.Sprintf("Installing helm plugins on \"%s\"", kubeNode.Hostname))
		os.InstallPackage("git", kubeNode.IP)
		os.RunCommandOn("helmfile init --force", kubeNode.IP, true)
		util.StopSpinner("", logsymbols.Success)
	}
}

func installLonghornPrereqs(nodes model.KubeNodes) {
	if !cfg.DeploymentCfg.Longhorn.Enabled {
		return
	}
	var pkg string
	switch os.InstallerType {
	case os.Apt:
		pkg = "open-iscsi"
	case os.Yum, os.Dnf:
		pkg = "iscsi-initiator-utils"
	}
	for _, node := range nodes.Nodes {
		if pkg != "" {
			os.InstallPackage(pkg, node.IP)
		}
		os.RunCommandOn("sudo systemctl enable iscsid", node.IP, true)
		os.RunCommandOn("sudo systemctl start iscsid", node.IP, true)
	}
}

func installLonghorn(nodes model.KubeNodes) {
	if !cfg.DeploymentCfg.Longhorn.Enabled {
		return
	}
	if !nodes.IncludeMaster() {
		return
	}
	firstMasterNode := nodes.GetMasterKubeNodes()[0]
	longhornVersion := getLonghornVersion()
	chartRef := "longhorn/longhorn"
	versionArg := fmt.Sprintf(" --version %s", longhornVersion)
	if IsoPath != "" {
		chartRef = fmt.Sprintf("%s/longhorn/longhorn-%s.tgz", constant.IsoMountDir, longhornVersion)
		versionArg = ""
		if !os.IsFileExistsOn("", chartRef, firstMasterNode.IP) {
			os.Exit(fmt.Sprintf("Longhorn chart \"%s\" not found. Build the iso with LONGHORN_VERSION or disable longhorn",
				chartRef), 1)
		}
	} else {
		chartRepo := cfg.DeploymentCfg.GetLonghornChartRepoUrl()
		util.StartSpinner("Adding Longhorn Helm repository")
		os.RunCommandOn(fmt.Sprintf("helm repo add longhorn %s 2>/dev/null || helm repo add longhorn %s --force-update",
			chartRepo, chartRepo), firstMasterNode.IP, true)
		os.RunCommandOn("helm repo update", firstMasterNode.IP, true)
		util.StopSpinner("", logsymbols.Success)
	}
	util.StartSpinner(fmt.Sprintf("Installing Longhorn %s", longhornVersion))
	helmArgs := getLonghornHelmArgs(firstMasterNode.IP)
	os.RunCommandOn(fmt.Sprintf("helm upgrade --install longhorn %s -n longhorn-system "+
		"--create-namespace%s%s", chartRef, versionArg, helmArgs), firstMasterNode.IP, false)
	util.StopSpinner("", logsymbols.Success)
	kube.WaitUntilPodsRunning([]string{"longhorn-system"})
	waitForStorage(firstMasterNode.IP)
	printLonghornUI(firstMasterNode.IP)
}

func CheckLonghornUI() {
	lh, harbor := cfg.DeploymentCfg.Longhorn, cfg.DeploymentCfg.Harbor
	if !lh.Enabled || lh.NodePort == 0 {
		return
	}
	if lh.NodePort < 30000 || lh.NodePort > 32767 {
		os.Exit("longhorn.nodePort must be between 30000 and 32767", 1)
	}
	if harbor.Enabled && lh.NodePort == harbor.NodePort {
		os.Exit("longhorn.nodePort and harbor.nodePort must differ", 1)
	}
}

func printLonghornUI(ip net.IP) {
	if port := cfg.DeploymentCfg.Longhorn.NodePort; port != 0 {
		fmt.Printf("Longhorn UI: http://%s/\nNodePort: %d/TCP\n", net.JoinHostPort(ip.String(), fmt.Sprint(port)), port)
	} else {
		fmt.Println("Longhorn UI: http://longhorn-frontend.longhorn-system.svc/ (cluster only)")
	}
}

func getLonghornHelmArgs(ip net.IP) string {
	lh := cfg.DeploymentCfg.Longhorn
	args := " --set service.ui.type=ClusterIP --set service.ui.nodePort=null"
	if lh.NodePort != 0 {
		args = fmt.Sprintf(" --set service.ui.type=NodePort --set service.ui.nodePort=%d", lh.NodePort)
	}
	if lh.DefaultDataPath != "" {
		args += fmt.Sprintf(" --set defaultSettings.defaultDataPath=%s", lh.DefaultDataPath)
	}
	if lh.DefaultReplicaCount > 0 {
		args += fmt.Sprintf(" --set defaultSettings.defaultReplicaCount=%d"+
			" --set persistence.defaultClassReplicaCount=%d", lh.DefaultReplicaCount, lh.DefaultReplicaCount)
	}
	if lh.StorageOverProvisioningPercentage > 0 {
		args += fmt.Sprintf(" --set defaultSettings.storageOverProvisioningPercentage=%d",
			lh.StorageOverProvisioningPercentage)
	}
	if lh.StorageMinimalAvailablePercentage > 0 {
		args += fmt.Sprintf(" --set defaultSettings.storageMinimalAvailablePercentage=%d",
			lh.StorageMinimalAvailablePercentage)
	}
	if lh.GuaranteedInstanceManagerCPU > 0 {
		args += fmt.Sprintf(" --set defaultSettings.guaranteedInstanceManagerCPU=%d", lh.GuaranteedInstanceManagerCPU)
	}
	if strings.TrimSpace(lh.Values) != "" {
		valuesFile := fmt.Sprintf("%s/longhorn-values.yaml", path.GetTKubeTmpDir(ip))
		os.CreateFile([]byte(lh.Values), valuesFile, ip)
		os.RunCommandOn(fmt.Sprintf("sudo chmod 644 %s", valuesFile), ip, true)
		args += fmt.Sprintf(" -f %s", valuesFile)
	}
	return args
}

func getLonghornVersion() string {
	if LonghornVersion != "" {
		return LonghornVersion
	}
	if cfg.DeploymentCfg.Longhorn.Version != "" {
		return cfg.DeploymentCfg.Longhorn.Version
	}
	return constant.DefaultLonghornVersion
}

func installMetrics(nodes model.KubeNodes) {
	if !cfg.DeploymentCfg.Metrics.Enabled || !nodes.IncludeMaster() {
		return
	}
	first := nodes.GetMasterKubeNodes()[0]
	version := getMetricsVersion()
	manifest := fmt.Sprintf("%s/metrics-components.yaml", path.GetTKubeTmpDir(first.IP))
	if IsoPath != "" {
		src := fmt.Sprintf("%s/metrics/components.yaml", constant.IsoMountDir)
		if !os.IsFileExistsOn("", src, first.IP) {
			os.Exit(fmt.Sprintf(
				"metrics-server manifest %s not found. Rebuild the iso with METRICS_SERVER_VERSION or disable metrics",
				src), 1)
		}
		util.StartSpinner(fmt.Sprintf("Copying metrics-server manifest from iso on \"%s\"", first.Hostname))
		os.RunCommandOn(fmt.Sprintf("sudo cp %s %s && sudo chown $(id -u):$(id -g) %s", src, manifest, manifest), first.IP, true)
		util.StopSpinner("", logsymbols.Success)
	} else {
		url := fmt.Sprintf("https://github.com/kubernetes-sigs/metrics-server/releases/download/v%s/components.yaml", version)
		util.StartSpinner(fmt.Sprintf("Downloading metrics-server %s manifest", version))
		os.RunCommandOn(fmt.Sprintf("wget -qO %s %s", manifest, url), first.IP, true)
		util.StopSpinner("", logsymbols.Success)
	}
	tuneMetricsManifest(first.IP, manifest)
	util.StartSpinner(fmt.Sprintf("Installing metrics-server %s", version))
	os.RunCommandOn(fmt.Sprintf("kubectl apply -f %s", manifest), first.IP, false)
	os.RunCommandOn("kubectl -n kube-system rollout status deployment/metrics-server --timeout=180s", first.IP, false)
	util.StopSpinner("", logsymbols.Success)
}

func tuneMetricsManifest(ip net.IP, manifest string) {
	m := cfg.DeploymentCfg.Metrics
	insecure := "false"
	if cfg.MetricsKubeletInsecureTLS() {
		insecure = "true"
	}
	script := fmt.Sprintf(`#!/bin/bash
set -e
f=%q
set_arg() {
  local name="$1" value="$2"
  [ -n "$value" ] || return 0
  if grep -q -- "--${name}=" "$f"; then
    sudo sed -i "s|--${name}=[^[:space:]]*|--${name}=${value}|" "$f"
  else
    local indent
    indent=$(sed -n 's/^\([[:space:]]*\)- --secure-port=.*/\1/p' "$f" | head -1)
    sudo sed -i "/--secure-port=/a\\${indent}- --${name}=${value}" "$f"
  fi
}
set_flag() {
  local name="$1" on="$2"
  if [ "$on" = true ]; then
    grep -q -- "--${name}$" "$f" && return 0
    local indent
    indent=$(sed -n 's/^\([[:space:]]*\)- --secure-port=.*/\1/p' "$f" | head -1)
    sudo sed -i "/--secure-port=/a\\${indent}- --${name}" "$f"
  else
    sudo sed -i "/--${name}$/d" "$f"
  fi
}
set_arg metric-resolution %q
set_arg kubelet-preferred-address-types %q
set_flag kubelet-insecure-tls %s
`, manifest, m.MetricResolution, m.KubeletPreferredAddressTypes, insecure)
	scriptPath := fmt.Sprintf("%s/tune-metrics.sh", path.GetTKubeTmpDir(ip))
	os.CreateFile([]byte(script), scriptPath, ip)
	os.RunCommandOn(fmt.Sprintf("bash %s", scriptPath), ip, true)
}

func getMetricsVersion() string {
	if MetricsVersion != "" {
		return MetricsVersion
	}
	if cfg.DeploymentCfg.Metrics.Version != "" {
		return cfg.DeploymentCfg.Metrics.Version
	}
	return constant.DefaultMetricsServerVersion
}

func installKeepAliveD(nodes model.KubeNodes) {
	for _, masterNode := range nodes.GetMasterKubeNodes() {
		os.RunCommandOn("sudo mkdir -p /etc/keepalived", masterNode.IP, true)
		os.RunCommandOn("sudo chmod -R 777 /etc/keepalived", masterNode.IP, true)
		os.InstallPackage("keepalived", masterNode.IP)
		keepalivedConfVars := util.TemplateVars{
			"Interface":       masterNode.Interface,
			"VirtualRouterID": cfg.DeploymentCfg.Keepalived.VirtualRouterId,
			"VirtualIP":       cfg.DeploymentCfg.Keepalived.VirtualIP,
			"Priority":        100,     // todo add to cfg
			"AuthPass":        "tkube", // todo add to cfg
		}
		rendered, err := util.RenderTemplate(templates.KeepalivedConf, keepalivedConfVars)
		os.ThrowIfError(err, 1)
		os.CreateFile([]byte(rendered), fmt.Sprintf("/etc/keepalived/%s", templates.KeepalivedConf.Name()),
			masterNode.IP)
		checkApiserverShVars := util.TemplateVars{
			"VirtualIP": cfg.DeploymentCfg.Keepalived.VirtualIP,
		}
		rendered, err = util.RenderTemplate(templates.CheckApiserverSh, checkApiserverShVars)
		os.ThrowIfError(err, 1)
		os.CreateFile([]byte(rendered), fmt.Sprintf("/etc/keepalived/%s", templates.CheckApiserverSh.Name()),
			masterNode.IP)
		os.RunCommandOn(fmt.Sprintf("sudo chmod -R 644 %s", "/etc/keepalived"), masterNode.IP, true)
		os.RunCommandOn(fmt.Sprintf("sudo chmod +x /etc/keepalived/%s", templates.CheckApiserverSh.Name()),
			masterNode.IP, true)
		os.RunCommandOn("sudo service keepalived restart", masterNode.IP, true)
	}
}

func initKubernetes(nodes model.KubeNodes, masterRecovery, resume bool) {
	var firstMasterNode *model.KubeNode
	var certKey string
	if masterRecovery {
		var mainMasterIP net.IP
		if nodes.Nodes[0].Hostname == cfg.DeploymentCfg.Nodes[0].Hostname {
			mainMasterIP = cfg.DeploymentCfg.Nodes[1].IP
		} else {
			mainMasterIP = cfg.DeploymentCfg.Nodes[0].IP
		}
		certKey = kube.UploadCerts(KubeVersion, mainMasterIP)
	}
	if resume {
		firstMasterNode = &cfg.DeploymentCfg.GetMasterKubeNodes()[0]
		if nodes.IncludeMaster() {
			certKey = kube.UploadCerts(KubeVersion, firstMasterNode.IP)
		}
	} else if nodes.IncludeMaster() && !masterRecovery {
		firstMasterNode = &nodes.GetMasterKubeNodes()[0]
		util.StartSpinner(fmt.Sprintf("Initializing kubernetes on \"%s\"", firstMasterNode.Hostname))
		certKey = kube.CreateCertKey(KubeVersion, firstMasterNode.IP)
		controlPlaneIP := firstMasterNode.IP
		if cfg.DeploymentCfg.Keepalived.Enabled {
			controlPlaneIP = cfg.DeploymentCfg.Keepalived.VirtualIP
		}
		os.CreateFile(kube.CreateCombinedKubeadmCfg(KubeVersion, controlPlaneIP, firstMasterNode.IP, certKey,
			cfg.DeploymentCfg, multiMasterDeployment),
			fmt.Sprintf("%s/kubeadm-config.yaml", path.GetTKubeCfgDir()), firstMasterNode.IP)
		util.StopSpinner("", logsymbols.Success)
		kubeConf := "net.bridge.bridge-nf-call-ip6tables = 1\nnet.bridge.bridge-nf-call-iptables = 1\nnet.ipv4.ip_forward = 1\n"
		os.CreateFile([]byte(kubeConf), "/etc/sysctl.d/kubernetes.conf", firstMasterNode.IP)
		os.RunCommandOn("sudo sysctl --system", firstMasterNode.IP, true)
		os.RunCommandOn(fmt.Sprintf("sudo kubeadm init --config %s/kubeadm-config.yaml --upload-certs",
			path.GetTKubeCfgDir()), firstMasterNode.IP, false)
	}
	if resume || (nodes.IncludeMaster() && !masterRecovery) {
		if !resume {
			os.RunCommandOn("mkdir -p $HOME/.kube", firstMasterNode.IP, true)
			os.RunCommandOn("sudo cp /etc/kubernetes/admin.conf $HOME/.kube/config", firstMasterNode.IP, true)
			os.RunCommandOn("sudo chown $(id -u):$(id -g) $HOME/.kube/config", firstMasterNode.IP, true)
			os.RunCommandOn("sudo mkdir -p /root/.kube", firstMasterNode.IP, true)
			os.RunCommandOn("sudo cp /etc/kubernetes/admin.conf /root/.kube/config", firstMasterNode.IP, true)
			os.RunCommandOn("sudo chown root:root /root/.kube/config && sudo chmod 600 /root/.kube/config", firstMasterNode.IP, true)
		}
		fmt.Println("Waiting for the Kubernetes API endpoint to become ready")
		os.RunCommandOn(`for i in $(seq 1 60); do kubectl --request-timeout=3s get --raw=/readyz >/dev/null 2>&1 && exit 0; sleep 2; done; echo "Kubernetes API endpoint did not become ready within the retry limit" >&2; exit 1`, firstMasterNode.IP, false)
		if !resume || !calicoInstalled(firstMasterNode.IP) {
			applyCalico(firstMasterNode)
		}
	}
	joinKubeNodes(nodes, firstMasterNode, certKey, masterRecovery, resume)
}

func applyCalico(firstMasterNode *model.KubeNode) {
	os.RunCommandOn(fmt.Sprintf("mkdir -p %s", path.GetTKubeTmpDir(firstMasterNode.IP)), firstMasterNode.IP, true)
	var calicoUrl string
	if IsoPath != "" {
		calicoUrl = fmt.Sprintf("%s/calico/calico-%s.yaml", constant.IsoMountDir, CalicoVersion)
	}
	if strings.HasPrefix(calicoUrl, "/") { // check local file
		os.RunCommandOn(fmt.Sprintf("mkdir -p %s && sudo cp %s %s/calico.yaml",
			path.GetTKubeTmpDir(firstMasterNode.IP), calicoUrl,
			path.GetTKubeTmpDir(firstMasterNode.IP)), firstMasterNode.IP, true)
	} else {
		os.RunCommandOn(fmt.Sprintf("rm -f %s/calico.yaml && wget -nc -qO %s/calico.yaml %s --no-check-certificate",
			path.GetTKubeTmpDir(firstMasterNode.IP), path.GetTKubeTmpDir(firstMasterNode.IP),
			cfg.DeploymentCfg.GetCalicoExactUrl(getCalicoVersion())), firstMasterNode.IP, true)
	}
	if cfg.DeploymentCfg.Kubernetes.ImageRegistry != constant.DefaultKubeImageRegistry {
		os.RunCommandOn(fmt.Sprintf("sed -i 's/docker.io/%s/' %s/calico.yaml",
			cfg.DeploymentCfg.Kubernetes.ImageRegistry, path.GetTKubeTmpDir(firstMasterNode.IP)),
			firstMasterNode.IP, true)
	}
	os.RunCommandOn(fmt.Sprintf("kubectl apply -f %s/calico.yaml", path.GetTKubeTmpDir(firstMasterNode.IP)),
		firstMasterNode.IP, true)
}

func joinKubeNodes(nodes model.KubeNodes, firstMasterNode *model.KubeNode, certKey string, masterRecovery, resume bool) {
	if firstMasterNode == nil {
		firstMasterNode = &cfg.DeploymentCfg.GetMasterKubeNodes()[0]
	}

	for _, workerNode := range nodes.GetWorkerKubeNodes() {
		os.RunCommandOn("mkdir -p $HOME/.kube", workerNode.IP, true)
		err := os.TransferFile("$HOME/.kube/config", "$HOME/.kube/config", firstMasterNode.IP, workerNode.IP)
		if err != nil {
			os.Exit(err.Error(), 1)
		}
	}

	for _, env := range cfg.DeploymentCfg.Kubernetes.Calico.EnvVars {
		kube.SetEnv("daemonset/calico-node", "kube-system", env)
	}
	if !masterRecovery {
		kube.WaitUntilPodsRunningWithName(kubeSystemPodNames(firstMasterNode.Hostname), "kube-system")
	}
	joinAsMasterCmd := ""
	if len(nodes.GetMasterKubeNodes()) > 1 || masterRecovery || (resume && nodes.IncludeMaster()) {
		if certKey == "" {
			certKey = os.RunCommandOn(
				fmt.Sprintf("cat %s/kubeadm-config.yaml | grep certificateKey | awk -F ':' '{print $2}' | xargs",
					path.GetTKubeCfgDir()), firstMasterNode.IP, true)
		}
		joinAsMasterCmd = os.RunCommandOn(
			fmt.Sprintf("sudo kubeadm token create --print-join-command --certificate-key %s", certKey),
			firstMasterNode.IP, true)
	}
	for _, masterNode := range nodes.GetMasterKubeNodes() {
		if !masterRecovery && masterNode.IP.Equal(firstMasterNode.IP) {
			continue
		}
		kubeConf := "net.bridge.bridge-nf-call-ip6tables = 1\nnet.bridge.bridge-nf-call-iptables = 1\nnet.ipv4.ip_forward = 1\n"
		os.CreateFile([]byte(kubeConf), "/etc/sysctl.d/kubernetes.conf", masterNode.IP)
		os.RunCommandOn("sudo sysctl --system", masterNode.IP, true)
		util.StartSpinner(fmt.Sprintf("Master node \"%s\" joining to cluster", masterNode.Hostname))
		joinCmd := fmt.Sprintf("%s --apiserver-advertise-address=%s", joinAsMasterCmd, masterNode.IP)
		os.RunCommandOn(fmt.Sprintf("sudo %s", joinCmd), masterNode.IP, true)
		util.StopSpinner(fmt.Sprintf("Master node \"%s\" has joined to cluster", masterNode.Hostname),
			logsymbols.Success)
		kube.WaitUntilPodsRunningWithName(kubeSystemPodNames(masterNode.Hostname), "kube-system")
		kube.UpdateServerInfoOnKubeAdminConf(masterNode.IP)
		kube.UpdateServerInfoOnKubeletConf(masterNode.IP)
		os.RunCommandOn("sudo service kubelet restart", masterNode.IP, true)
		os.RunCommandOn("mkdir -p $HOME/.kube", masterNode.IP, true)
		os.RunCommandOn("sudo cp /etc/kubernetes/admin.conf $HOME/.kube/config", masterNode.IP, true)
		os.RunCommandOn("sudo chown $(id -u):$(id -g) $HOME/.kube/config", masterNode.IP, true)
	}
	var joinAsWorkerCmd string
	for _, workerNode := range nodes.GetWorkerKubeNodes() {
		kubeConf := "net.bridge.bridge-nf-call-ip6tables = 1\nnet.bridge.bridge-nf-call-iptables = 1\nnet.ipv4.ip_forward = 1\n"
		os.CreateFile([]byte(kubeConf), "/etc/sysctl.d/kubernetes.conf", workerNode.IP)
		os.RunCommandOn("sudo sysctl --system", workerNode.IP, true)
		if joinAsWorkerCmd == "" {
			joinAsWorkerCmd = os.RunCommandOn("sudo kubeadm token create --print-join-command",
				firstMasterNode.IP, true)
		}
		util.StartSpinner(fmt.Sprintf("Worker node \"%s\" joining to cluster", workerNode.Hostname))
		os.RunCommandOn(fmt.Sprintf("sudo %s", joinAsWorkerCmd), workerNode.IP, true)
		util.StopSpinner(fmt.Sprintf("Worker node \"%s\" has joined to cluster", workerNode.Hostname),
			logsymbols.Success)
	}
	if cfg.DeploymentCfg.Kubernetes.SchedulePodsOnMasters {
		os.RunCommandOn("kubectl taint nodes --all node-role.kubernetes.io/master- || true",
			firstMasterNode.IP, false)
		os.RunCommandOn("kubectl taint nodes --all node-role.kubernetes.io/control-plane- || true",
			firstMasterNode.IP, false)
	}
	if resume && len(nodes.Nodes) == 0 {
		kube.WaitUntilPodsRunning([]string{"kube-system"})
		return
	}
	time.Sleep(10 * time.Second)
	for _, node := range nodes.Nodes {
		os.RunCommandOn("sudo systemctl restart containerd", node.IP, true)
	}
	time.Sleep(10 * time.Second)
	kube.WaitUntilPodsRunning([]string{"kube-system"})
}

func kubeSystemPodNames(nodeName string) []string {
	var podNames []string
	podNames = append(podNames, fmt.Sprintf("kube-controller-manager-%s", nodeName))
	podNames = append(podNames, fmt.Sprintf("kube-scheduler-%s", nodeName))
	podNames = append(podNames, fmt.Sprintf("kube-apiserver-%s", nodeName))
	return podNames
}

func getCalicoVersion() string {
	if CalicoVersion == "auto" {
		kubeSemVer, _ := version.NewVersion(KubeVersion)
		kube137Ver, _ := version.NewVersion("1.37")
		kube132Ver, _ := version.NewVersion("1.32")
		kube127Ver, _ := version.NewVersion("1.27")
		kube124Ver, _ := version.NewVersion("1.24")
		kube123Ver, _ := version.NewVersion("1.23")
		kube122Ver, _ := version.NewVersion("1.22")
		kube121Ver, _ := version.NewVersion("1.21")
		kube120Ver, _ := version.NewVersion("1.20")
		kube119Ver, _ := version.NewVersion("1.19")
		kube118Ver, _ := version.NewVersion("1.18")
		if kubeSemVer.GreaterThanOrEqual(kube137Ver) {
			return "3.33.1"
		} else if kubeSemVer.GreaterThanOrEqual(kube132Ver) {
			return "3.31.2"
		} else if kubeSemVer.GreaterThanOrEqual(kube127Ver) {
			return "3.27.2"
		} else if kubeSemVer.GreaterThanOrEqual(kube124Ver) {
			return "3.26.4"
		} else if kubeSemVer.GreaterThanOrEqual(kube123Ver) {
			return "3.25.2"
		} else if kubeSemVer.GreaterThanOrEqual(kube122Ver) {
			return "3.24.6"
		} else if kubeSemVer.GreaterThanOrEqual(kube121Ver) {
			return "3.23"
		} else if kubeSemVer.GreaterThanOrEqual(kube120Ver) {
			return "3.21"
		} else if kubeSemVer.GreaterThanOrEqual(kube119Ver) {
			return "3.20"
		} else if kubeSemVer.GreaterThanOrEqual(kube118Ver) {
			return "3.18"
		} else { // kube version between 1.17 and 1.18
			return "3.17"
		}
	} else {
		return CalicoVersion
	}
}
