```shell
make iso OS_NAME=ubuntu OS_VERSION=22.04 DOCKER_VERSION=29.8.0 KUBE_VERSION=1.35.8
```

Kubernetes and Longhorn in one iso (ubuntu only for now; empty `LONGHORN_VERSION` skips Longhorn):

```shell
make iso OS_NAME=ubuntu OS_VERSION=22.04 DOCKER_VERSION=29.8.0 KUBE_VERSION=1.35.8 LONGHORN_VERSION=1.12.2
```

```shell
make iso OS_NAME=centos OS_VERSION=7 DOCKER_VERSION=20.10.24 KUBE_VERSION=1.30.2
```

```shell
make iso OS_NAME=rockylinux OS_VERSION=9 DOCKER_VERSION=20.10.24 KUBE_VERSION=1.30.2
```

```shell
make iso OS_NAME=ubuntu OS_VERSION=18.04 DOCKER_VERSION=20.10.24 KUBE_VERSION=1.18.3 \
  KUBE_REPO_KEY="https://repo.example.org/repository/external-raw/gpg-keys/kube.gpg" \
  KUBE_REPO_ADDRESS="https://repo.example.org/repository/kubernetes kubernetes-xenial main" \
  EXTRA_DOCKER_BUILD_ARGS="--add-host=repo.example.org:192.0.2.10"
```

```shell
make iso OS_NAME=ubuntu OS_VERSION=18.04 DOCKER_VERSION=19.03.9 KUBE_VERSION=1.18.3 \
  ETCD_VERSION=3.3.4 \
  HELM_VERSION=3.5.4 \
  CALICO_VERSION=3.17.2 \
  CALICO_URL=https://repo.example.org/repository/external-raw/calico/calico-3.17.2.yaml \
  KUBE_REPO_KEY="https://repo.example.org/repository/external-raw/gpg-keys/kubernetes-apt.gpg" \
  KUBE_REPO_ADDRESS="https://repo.example.org/repository/kubernetes-apt-stable stable main" \
  EXTRA_DOCKER_BUILD_ARGS="--add-host=repo.example.org:192.0.2.10"
```

```shell
make iso OS_NAME=redhatubi OS_VERSION=9.6-source DOCKER_VERSION=29.2.1 KUBE_VERSION=1.34.4
```
