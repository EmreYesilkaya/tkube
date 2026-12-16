#!/usr/bin/env bash
# tkube VirtualBox/Vagrant lab helpers (bash / WSL / Linux)
#
#   ./lab.sh up
#   ./lab.sh destroy
#   ./lab.sh up --n 3 --image bento/ubuntu-22.04 --memory 4096
#
# Default memory 4096 MB: k8s + Longhorn need headroom on 2-vCPU lab nodes.

set -euo pipefail

usage() {
  echo "Usage: $0 up|destroy [--n N] [--image BOX] [--memory MB]" >&2
  exit 1
}

ACTION="${1:-}"
shift || true

N=3
IMAGE_NAME="bento/ubuntu-22.04"
MEMORY=4096

while [[ $# -gt 0 ]]; do
  case "$1" in
    --n|--N) N="$2"; shift 2 ;;
    --image) IMAGE_NAME="$2"; shift 2 ;;
    --memory) MEMORY="$2"; shift 2 ;;
    *) usage ;;
  esac
done

[[ "$ACTION" == up || "$ACTION" == destroy ]] || usage

cd "$(dirname "$0")"

export N IMAGE_NAME MEMORY

clean_vagrant_state() {
  vagrant destroy -f 2>/dev/null || true
  rm -rf .vagrant
}

if [[ "$ACTION" == destroy ]]; then
  echo "Destroying ${N} node(s) (IMAGE_NAME=${IMAGE_NAME}) ..."
  clean_vagrant_state
  echo "Lab destroyed (.vagrant removed)."
  exit 0
fi

echo "Recreating lab: N=${N} IMAGE_NAME=${IMAGE_NAME} MEMORY=${MEMORY}MB ..."
clean_vagrant_state
vagrant up

echo ""
echo "Lab is up. Nodes:"
for ((i = 1; i <= N; i++)); do
  ip="192.168.50.$((i * 10))"
  echo "  node${i}  ${ip}  (ssh vagrant@${ip}, password: vagrant)"
done
echo ""
echo "Next steps (from test/):"
echo '  sshpass -p vagrant ssh vagrant@192.168.50.10 "mkdir -p \$HOME/.tkube/config"'
if [[ "$N" -ge 3 ]]; then
  echo "  sshpass -p vagrant scp config/deployment-ubuntu.yaml vagrant@192.168.50.10:/home/vagrant/.tkube/config/deployment.yaml"
else
  echo "  sshpass -p vagrant scp config/deployment-ubuntu-single.yaml vagrant@192.168.50.10:/home/vagrant/.tkube/config/deployment.yaml"
fi
echo "  go run ../main.go install --remote 192.168.50.10"
echo ""
echo "Tear down: ./lab.sh destroy"