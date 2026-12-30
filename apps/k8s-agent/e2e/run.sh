#!/usr/bin/env bash
# The end-to-end tests (make k8s_agent_e2e): the Kubernetes agent's, and agent
# Sessions'.
#
# It starts, on the kind Docker network:
#   - a kind cluster,
#   - a plain-HTTP OCI registry holding the demo chart and two demo images,
#   - a ChartMuseum, a Helm chart repository served over HTTPS with a CA made
#     for the run and basic auth, which the test publishes the demo chart to,
#   - PostgreSQL, Valkey, the control plane, migrated and bootstrapped, and the
#     gateway, which serves Ivaldi's tools to Sessions,
# loads the agent's image into the cluster, and runs the e2e Go tests, which
# drive everything else through the control plane's API. The Sessions test runs
# a worker on this machine, with Sessions in containers, and stands in for
# GitHub and the model itself (sessions_test.go).
#
# Needs docker, kind, helm, curl, git, go, and openssl. Set IVALDI_E2E_KEEP=1
# to keep everything running afterwards; run it again to start over.
#
# Set IVALDI_E2E_DOPPLER_TOKEN, _PROJECT, _CONFIG, and _SECRET to also read a
# secret from a brokered Doppler store (see doppler_test.go); the cluster and
# the control plane then need to reach api.doppler.com. Add
# IVALDI_E2E_DOPPLER_IDENTITY_ID and IVALDI_E2E_EXTERNAL_URL to read it through
# a federated store too: Doppler fetches the control plane's issuer at
# $IVALDI_E2E_EXTERNAL_URL/federation, so that address must be public HTTPS
# that reaches port 18660 here, such as a tunnel.
#
# Set IVALDI_E2E_HARNESS=claude-code to run the Session with Claude Code.
# Set IVALDI_E2E_MODEL, _MODEL_BASE_URL, and _MODEL_KEY_FILE to run the Session
# with a real model instead of the recorded one, such as
# openrouter/deepseek/deepseek-v4.1-flash-1214 at https://openrouter.ai/api.
# Add IVALDI_E2E_RECORD=1 to replace the recording with that run.
#
# Set IVALDI_E2E_EXEDEV_API_TOKEN_FILE or IVALDI_E2E_BOXD_API_KEY_FILE, and
# IVALDI_E2E_SANDBOX_BASE to an image or snapshot the provider can start, to run
# the Session at a real sandbox provider instead of in a container.
set -euo pipefail

root=$(cd "$(dirname "$0")/../../.." && pwd)
here="$root/apps/k8s-agent/e2e"

# config.yml names these containers.
name=ivaldi-e2e
network=kind
registry="$name-registry"
postgres="$name-postgres"
valkey="$name-valkey"
chartmuseum="$name-chartmuseum"
ivaldi="$name-ivaldi"
gateway="$name-gateway"
# config.yml names these ports: the API's in external_url, the gateway's in
# the MCP resource, and the stand-in GitHub's, which the test serves on this
# machine, in web_url.
api_port=18660
gateway_port=18663
github_port=18670
registry_port=${IVALDI_E2E_REGISTRY_PORT:-15000}
chartmuseum_port=${IVALDI_E2E_CHARTMUSEUM_PORT:-15080}

work=$(mktemp -d)
export KUBECONFIG="$work/kubeconfig"

log() { printf '\n==> %s\n' "$*"; }

cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		log "Failed; the control plane's, the gateway's, and the agent's logs follow"
		docker logs --tail 200 "$ivaldi" 2>&1 || true
		docker logs --tail 50 "$gateway" 2>&1 || true
		kubectl_node logs -n ivaldi-k8s-agent deployment/ivaldi-k8s-agent --tail 200 2>&1 || true
		kubectl_node get all -A 2>&1 || true
	fi
	if [ "${IVALDI_E2E_KEEP:-}" = 1 ]; then
		log "Kept: KUBECONFIG=$KUBECONFIG, API http://127.0.0.1:$api_port, admin password in $work/admin-password"
	else
		teardown
		rm -rf "$work"
	fi
	exit "$status"
}

teardown() {
	kind delete cluster --name "$name" >/dev/null 2>&1 || true
	docker rm -f "$registry" "$chartmuseum" "$postgres" "$valkey" "$ivaldi" "$gateway" >/dev/null 2>&1 || true
}

# kubectl from the kind node, so the host needs none.
kubectl_node() { docker exec "$name-control-plane" kubectl --kubeconfig /etc/kubernetes/admin.conf "$@"; }

# digest prints the manifest digest the registry serves for repository:tag.
digest() {
	curl -fsSI \
		-H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json' \
		"http://127.0.0.1:$registry_port/v2/$1/manifests/$2" |
		tr -d '\r' | sed -n 's/^[Dd]ocker-[Cc]ontent-[Dd]igest: //p'
}

wait_for() {
	local what=$1
	shift
	for _ in $(seq 1 60); do
		if "$@" >/dev/null 2>&1; then return 0; fi
		sleep 2
	done
	echo "timed out waiting for $what" >&2
	return 1
}

# issue_certificate writes tls.crt, tls.key, and ca.crt to a directory, for the
# given common name and alternative names, from a CA made for this run.
issue_certificate() {
	local dir=$1 common_name=$2 names=$3
	mkdir -p "$dir"
	if [ ! -f "$work/ca.crt" ]; then
		openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 -subj "/CN=Ivaldi e2e CA" \
			-addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign" \
			-keyout "$work/ca.key" -out "$work/ca.crt" 2>/dev/null
	fi
	cp "$work/ca.crt" "$dir/ca.crt"
	openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$common_name" \
		-keyout "$dir/tls.key" -out "$dir/tls.csr" 2>/dev/null
	printf 'subjectAltName=%s\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE\n' "$names" >"$dir/tls.ext"
	openssl x509 -req -in "$dir/tls.csr" -CA "$work/ca.crt" -CAkey "$work/ca.key" -CAcreateserial \
		-days 1 -extfile "$dir/tls.ext" -out "$dir/tls.crt" 2>/dev/null
	rm "$dir/tls.csr" "$dir/tls.ext"
}

teardown
trap cleanup EXIT

log "Creating the kind cluster"
kind create cluster --name "$name" --config "$here/kind.yaml" --kubeconfig "$KUBECONFIG" --wait 120s

log "Starting the registry, ChartMuseum, PostgreSQL, and Valkey"
docker run -d --name "$registry" --network "$network" -p "127.0.0.1:$registry_port:5000" registry:3 >/dev/null
# ChartMuseum's certificate comes from a CA only this run trusts, as a
# self-hosted chart repository's often does, so the runtime agent fetches
# from it only with registry.caBundle. It names the container, which the
# runtime agent uses, and 127.0.0.1, which the test publishes through.
museum="$work/chartmuseum"
issue_certificate "$museum" "$chartmuseum" "DNS:$chartmuseum,IP:127.0.0.1"
# The stand-in GitHub's names host.docker.internal, which the control plane
# uses, and 127.0.0.1, which the worker clones from.
github="$work/github"
issue_certificate "$github" host.docker.internal "DNS:host.docker.internal,IP:127.0.0.1"
openssl rand -hex 16 >"$work/chartmuseum-password"
# ChartMuseum runs as 1000; these are throwaway.
chmod 755 "$museum" && chmod 644 "$museum"/*
# Basic auth guards reads too, so the runtime agent needs the pull Secret's
# credentials; overwriting lets the test republish a version with other bytes.
docker run -d --name "$chartmuseum" --network "$network" -p "127.0.0.1:$chartmuseum_port:8080" \
	-v "$museum:/tls:ro" \
	-e STORAGE=local -e STORAGE_LOCAL_ROOTDIR=/tmp/charts \
	-e TLS_CERT=/tls/tls.crt -e TLS_KEY=/tls/tls.key \
	-e BASIC_AUTH_USER=ivaldi -e BASIC_AUTH_PASS="$(cat "$work/chartmuseum-password")" \
	-e ALLOW_OVERWRITE=true \
	ghcr.io/helm/chartmuseum:v0.16.6 >/dev/null
docker run -d --name "$postgres" --network "$network" \
	-e POSTGRES_USER=ivaldi -e POSTGRES_PASSWORD=ivaldi -e POSTGRES_DB=ivaldi postgres:17.5-alpine3.22 >/dev/null
docker run -d --name "$valkey" --network "$network" valkey/valkey:8.1-alpine3.22 >/dev/null

# Every node pulls from the registry over plain HTTP, by its name on the
# kind network.
for node in $(kind get nodes --name "$name"); do
	dir="/etc/containerd/certs.d/$registry:5000"
	docker exec "$node" mkdir -p "$dir"
	printf '[host."http://%s:5000"]\n  capabilities = ["pull", "resolve"]\n' "$registry" |
		docker exec -i "$node" cp /dev/stdin "$dir/hosts.toml"
done

log "Building the images"
# Each image carries its own component's version, as CI stamps them.
commit=$(git -C "$root" rev-parse --short HEAD)
built=$(git -C "$root" log -1 --format=%cI)
control_plane_version=$("$root/scripts/version.sh" ivaldi)
agent_version=$("$root/scripts/version.sh" ivaldi-k8s-agent)
docker build -q -f "$root/apps/control-plane/Dockerfile" \
	--build-arg VERSION="$control_plane_version" --build-arg COMMIT="$commit" --build-arg BUILDTIME="$built" \
	-t ivaldi:e2e "$root" >/dev/null &
control_plane_build=$!
harness="${IVALDI_E2E_HARNESS:-opencode}"
if [ -z "${IVALDI_E2E_SANDBOX_BASE:-}" ]; then
	docker build -q --platform linux/amd64 --target "$harness" -t "ivaldi-sandbox-$harness:e2e" "$root/deploy/sandbox/opencode" >/dev/null
fi
# The local tag adds the provider that runs Sessions in containers here.
(cd "$root" && go build -tags local -o "$work/ivaldi" ./apps/control-plane/cmd)
docker build -q -f "$root/apps/k8s-agent/Dockerfile" --build-arg VERSION="$agent_version" -t ivaldi-k8s-agent:e2e "$root" >/dev/null
wait "$control_plane_build"
kind load docker-image ivaldi-k8s-agent:e2e --name "$name"

log "Pushing the demo chart and images"
wait_for "the registry" curl -fs "http://127.0.0.1:$registry_port/v2/"
# Two builds of one image that differ only in a label, so each has its own
# digest. pause runs until stopped and is ready as soon as it starts.
for build in 1 2; do
	printf 'FROM registry.k8s.io/pause:3.10\nLABEL build.ivaldi.e2e=%s\n' "$build" |
		docker build -q -t "127.0.0.1:$registry_port/demo:$build" - >/dev/null
	docker push -q "127.0.0.1:$registry_port/demo:$build" >/dev/null
done
helm package "$here/testdata/demo" --destination "$work" >/dev/null
# The same chart and version with other bytes, which the test republishes to
# ChartMuseum after a Release pinned the first.
cp -R "$here/testdata/demo" "$work/demo-republished"
sed -i.bak 's/^description: .*/description: The demo chart, republished with other bytes./' "$work/demo-republished/Chart.yaml"
rm "$work/demo-republished/Chart.yaml.bak"
mkdir -p "$work/republished"
helm package "$work/demo-republished" --destination "$work/republished" >/dev/null
helm push "$work/demo-0.1.0.tgz" "oci://127.0.0.1:$registry_port/charts" --plain-http >/dev/null 2>&1

image1=$(digest demo 1)
image2=$(digest demo 2)
chart=$(digest charts/demo 0.1.0)
[ -n "$image1" ] && [ -n "$image2" ] && [ -n "$chart" ] || { echo "could not read the pushed digests" >&2; exit 1; }
wait_for "ChartMuseum" curl -fs --cacert "$museum/ca.crt" -u "ivaldi:$(cat "$work/chartmuseum-password")" \
	"https://127.0.0.1:$chartmuseum_port/index.yaml"

log "Migrating the database"
wait_for "PostgreSQL" docker exec "$postgres" pg_isready -U ivaldi -d ivaldi
docker run --rm --network "$network" -v "$root/apps/control-plane/internal:/capabilities:ro" \
	--entrypoint /bin/sh migrate/migrate:v4.20.1 -ec '
for dir in /capabilities/*/migrations; do
	ls "$dir"/*.up.sql >/dev/null 2>&1 || continue
	capability=$(basename "$(dirname "$dir")")
	table=$capability
	[ "$capability" = versioncontrol ] && table=version_control
	migrate -path "$dir" -database "postgres://ivaldi:ivaldi@'"$postgres"':5432/ivaldi?sslmode=disable&x-migrations-table=${table}_schema_migrations" up
done' >/dev/null

log "Starting the control plane"
mkdir -p "$work/secrets"
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$work/secrets/signing.pem" 2>/dev/null
openssl rand -hex 16 >"$work/secrets/admin-password"
# The key-encryption key that seals brokered stores' minting credentials.
openssl rand -base64 32 >"$work/secrets/kek"
# The federation issuer's signing key, for federated stores.
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$work/secrets/federation.pem" 2>/dev/null
# The gateway's key pair, and the GitHub App's key and client secret.
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$work/secrets/gateway.pem" 2>/dev/null
openssl pkey -in "$work/secrets/gateway.pem" -pubout -out "$work/secrets/gateway.pub" 2>/dev/null
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$work/secrets/github-app.pem" 2>/dev/null
openssl rand -hex 16 >"$work/secrets/github-client-secret"
cp "$work/ca.crt" "$work/secrets/ca.crt"
cp "$work/secrets/admin-password" "$work/admin-password"
# The image runs as nonroot (65532); these are throwaway.
chmod 755 "$work/secrets" && chmod 644 "$work/secrets"/*
# A public address, when given, replaces config.yml's external_url, so the
# federation issuer names it.
external_url=()
if [ -n "${IVALDI_E2E_EXTERNAL_URL:-}" ]; then external_url=(-e "IVALDI_EXTERNAL_URL=$IVALDI_E2E_EXTERNAL_URL"); fi
# SSL_CERT_FILE adds the run's CA to the image's own, for the stand-in GitHub.
docker run -d --name "$ivaldi" --network "$network" -p "127.0.0.1:$api_port:8660" "${external_url[@]}" \
	--add-host host.docker.internal:host-gateway -e SSL_CERT_FILE=/e2e/ca.crt \
	-v "$here/config.yml:/e2e-config.yml:ro" -v "$work/secrets:/e2e:ro" \
	ivaldi:e2e serve --config /e2e-config.yml >/dev/null
docker run -d --name "$gateway" --network "$network" -p "127.0.0.1:$gateway_port:8663" "${external_url[@]}" \
	-v "$here/config.yml:/e2e-config.yml:ro" -v "$work/secrets:/e2e:ro" \
	ivaldi:e2e gateway --config /e2e-config.yml >/dev/null
wait_for "the control plane" curl -fs "http://127.0.0.1:$api_port/healthz"
wait_for "the gateway" curl -fs "http://127.0.0.1:$gateway_port/healthz"

log "Running the tests"
cd "$root"
IVALDI_E2E_API_URL="http://127.0.0.1:$api_port" \
	IVALDI_E2E_CLUSTER_API_URL="http://$ivaldi:8660" \
	IVALDI_E2E_ADMIN_EMAIL=admin@e2e.ivaldi.test \
	IVALDI_E2E_ADMIN_PASSWORD="$(cat "$work/admin-password")" \
	IVALDI_E2E_REGISTRY="$registry:5000" \
	IVALDI_E2E_CHART_DIGEST="$chart" \
	IVALDI_E2E_IMAGE_DIGESTS="$image1,$image2" \
	IVALDI_E2E_AGENT_IMAGE=ivaldi-k8s-agent:e2e \
	IVALDI_E2E_AGENT_CHART="$root/deploy/helm/ivaldi-k8s-agent" \
	IVALDI_E2E_CHARTMUSEUM_URL="https://127.0.0.1:$chartmuseum_port" \
	IVALDI_E2E_CHARTMUSEUM_CLUSTER_URL="https://$chartmuseum:8080" \
	IVALDI_E2E_CHARTMUSEUM_USERNAME=ivaldi \
	IVALDI_E2E_CHARTMUSEUM_PASSWORD="$(cat "$work/chartmuseum-password")" \
	IVALDI_E2E_CHARTMUSEUM_CA_FILE="$museum/ca.crt" \
	IVALDI_E2E_CHART_ARCHIVE="$work/demo-0.1.0.tgz" \
	IVALDI_E2E_REPUBLISHED_CHART_ARCHIVE="$work/republished/demo-0.1.0.tgz" \
	IVALDI_E2E_WORKER_BINARY="$work/ivaldi" \
	IVALDI_E2E_MCP_URL="http://127.0.0.1:$gateway_port/mcp" \
	IVALDI_E2E_GITHUB_PORT="$github_port" \
	IVALDI_E2E_GITHUB_TLS_DIR="$github" \
	IVALDI_E2E_SANDBOX_BASE="${IVALDI_E2E_SANDBOX_BASE:-ivaldi-sandbox-$harness:e2e}" \
	go test -tags e2e -count=1 -v -timeout 15m ./apps/k8s-agent/e2e/
