#!/usr/bin/env bash
# Accept RoundJob's CronJob HTTP API against a kind cluster this script creates.
# The cluster is deleted on exit. It never reads an ambient KUBECONFIG, so it
# cannot target a remote or user-owned cluster.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

cluster=roundjob-cronjob-it
kind_version=v0.33.0

if ! docker info >/dev/null 2>&1; then
  echo "docker is required and the current user must be able to talk to the daemon. See docs/k8s-cronjob-it.md" >&2
  exit 1
fi

kind_bin=${KIND:-}
if [[ -z "$kind_bin" ]]; then
  if command -v kind >/dev/null 2>&1; then
    kind_bin=$(command -v kind)
  else
    arch=$(uname -m)
    case "$arch" in
      x86_64) arch=amd64 ;;
      aarch64 | arm64) arch=arm64 ;;
      *)
        echo "unsupported architecture $arch" >&2
        exit 1
        ;;
    esac
    kind_bin="$root/.cache/kind-${kind_version}-linux-${arch}"
    if [[ ! -x "$kind_bin" ]]; then
      mkdir -p "$root/.cache"
      tmp=$(mktemp)
      curl -fsSL -o "$tmp" "https://kind.sigs.k8s.io/dl/${kind_version}/kind-linux-${arch}"
      chmod +x "$tmp"
      mv "$tmp" "$kind_bin"
    fi
  fi
fi

kube_dir=$(mktemp -d)
kube="$kube_dir/kubeconfig"
export KUBECONFIG="$kube"

cleanup() {
  "$kind_bin" delete cluster --name "$cluster" >/dev/null 2>&1 || true
  rm -rf "$kube_dir"
}
on_err() {
  echo "---- kind nodes ----" >&2
  docker ps -a --filter "label=io.x-k8s.kind.cluster=$cluster" >&2 || true
  cleanup
  exit 1
}
trap on_err ERR
trap cleanup EXIT

"$kind_bin" delete cluster --name "$cluster" >/dev/null 2>&1 || true
"$kind_bin" create cluster --name "$cluster" --wait 180s

if ! grep -Eq 'server: https://(127\.0\.0\.1|localhost|\[::1\]):' "$kube"; then
  echo "refusing kubeconfig that does not point at a loopback API server" >&2
  exit 1
fi

if command -v helm >/dev/null 2>&1; then
  helm template roundjob deploy/helm/roundjob \
    --set secret.databaseUrl='postgres://user:pass@pg:5432/roundjob?sslmode=disable' \
    --set secret.accessToken='replace-me' \
    --set secret.sessionSecret='replace-me-16chars' \
    --set secret.adminPassword='replace-me' \
    --set config.redisAddr=redis:6379 >/dev/null
  helm template roundjob deploy/helm/roundjob \
    --set secret.databaseUrl='postgres://user:pass@pg:5432/roundjob?sslmode=disable' \
    --set secret.accessToken='replace-me' \
    --set secret.sessionSecret='replace-me-16chars' \
    --set secret.adminPassword='replace-me' \
    --set config.redisAddr=redis:6379 \
    --set config.k8sNamespaceAllowlist='*' >/dev/null
fi

ROUNDJOB_K8S_IT_KUBECONFIG="$kube" go test -tags integration -count=1 -timeout 15m ./test/k8scron/
echo "kubernetes CronJob acceptance passed"
