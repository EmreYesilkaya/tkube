# tkube

Multi-master Kubernetes installer. On Linux, tkube installs every node in the config, including the machine it runs on. On Windows it only runs with `--remote <node-ip>`.

Config file: `~/.tkube/config/deployment.yaml`  
Examples: `test/config/`

## Roadmap

- [x] CentOS support
- [x] Add worker node
- [ ] Do not install required images if exists
- [ ] CentOS versionlock delete before installation
- [ ] Override registry if ISO installation
- [x] Rocky Linux support
- [x] Set log retention and size for kube>=1.24 from kubelet config
- [ ] Set max pod count for cluster
- [x] Set fs.inotify.max_user_watches to enough value
- [ ] Update containerd.io if older version installed
- [x] Handle containerd.io for kube>=1.24 separately from docker-ce
- [ ] Different network plugin support
    - [ ] Flannel
    - [ ] none
- [x] Include helmfile package and required plugins
- [x] Kubernetes 1.37 (kubeadm v1beta4, pause 3.10.2, Calico 3.33.1)
- [x] Pause image follows the Kubernetes version; keep a custom sandbox image
- [x] metrics-server
- [x] Longhorn
- [x] Select Helm and Helmfile versions
- [x] Write crictl.yaml and install nerdctl
- [x] Kubelet image GC: high 75, low 50, 168h from Kubernetes 1.30
- [x] Offline install drops internet kubernetes and docker package lists
- [x] Offline install copies Helm, Helmfile, and etcd from the ISO
- [x] Align node clocks before etcd
- [x] Stop kubelet and containerd before kubeadm reset
- [x] Hyper-V lab and ISO builder
- [x] Startup banner
- [ ] Certificate work

## Versions

Empty values use these defaults.

| Component | Default |
|---|---|
| Kubernetes | 1.34.2 (`--kube` must be the full version, for example `1.37.4`) |
| Calico | auto: 3.31.2 for 1.34–1.36, 3.33.1 for 1.37 |
| pause | auto: 3.10.1 for 1.34–1.36, 3.10.2 for 1.37 |
| etcd | 3.5.25 |
| Helm | 3.13.3 |
| Helmfile | 0.160.0 |
| containerd | distribution package |
| Docker | 28.5.2, when Docker is installed |
| nerdctl | 2.1.3 |
| crictl | `<kube major>.<kube minor>.0` |
| Longhorn | 1.7.2 |
| metrics-server | 0.8.1 |

Helmfile 1.9.0 needs Helm 3.18.6 or newer. Set both, or `helmfile init` tries to upgrade Helm itself.

```yaml
helm:
  version: 3.13.3
helmfile:
  version: 0.160.0
```

`--helm` and `--helmfile` override the config. An ISO overrides both from its `versions` file.

## Install

Online, from the first node:

```shell
./tkube install --kube 1.37.4 --longhorn 1.12.2
```

From Windows:

```shell
tkube.exe install --remote 192.168.50.10 --kube 1.37.4 --longhorn 1.12.2
```

Workers are `kubeType: worker` in the same file. They join with `kubeadm join`. etcd, Helm, Helmfile, and keepalived stay on the masters. Do not give a worker the keepalived virtual IP.

Offline ISO (more examples in `offline/README.md`):

```shell
make iso OS_NAME=ubuntu OS_VERSION=22.04 DOCKER_VERSION=29.8.0 \
  KUBE_VERSION=1.37.4 LONGHORN_VERSION=1.12.2 \
  HELM_VERSION=3.13.3 HELMFILE_VERSION=0.160.0
```

```shell
./tkube install --iso /home/vagrant/iso/ubuntu-22.04_kube-1.37.4_registry-<version>.iso
```

The ISO path is on the node where tkube runs.

## Hyper-V lab

Administrator PowerShell, from `test`:

```shell
.\lab.ps1 up
.\lab.ps1 builder
```

`up` creates `tkube-node1`–`tkube-node3` at `192.168.50.10`, `.20`, and `.30`. `builder` is `192.168.50.100` and is only for building the ISO. SSH user and password are `vagrant`. Each node is 4 GB; the builder does not fit beside three running nodes on a 32 GB host.

## Shell completion

```shell
source <(tkube completion bash)
echo 'source <(tkube completion bash)' >>~/.bashrc
```
