#!/usr/bin/env bash
# Checks that a sandbox provider meets the SSH and egress requirements in
# docs/design/sessions.md. Run it from the machine that plays the
# worker, once the sandbox is up with outbound traffic blocked.
#
#   check-sandbox-tunnel.sh <host> <port> <user> <private key> <known_hosts file>
#
# The known_hosts file must hold the host key obtained from the provider's API,
# not from ssh-keyscan. It makes no change to the sandbox and needs python3
# here, and bash and curl in the sandbox.
set -uo pipefail
[ $# -eq 5 ] || { sed -n "2,11p" "$0"; exit 2; }
host=$1 port=$2 user=$3 key=$4 known=$5

work=$(mktemp -d)
web='' tunnel=''
cleanup() {
	[ -n "$tunnel" ] && kill "$tunnel" 2>/dev/null
	[ -n "$web" ] && kill "$web" 2>/dev/null
	rm -rf "$work"
}
trap cleanup EXIT

failed=0
result() { printf '%-4s %s\n' "$1" "$2"; if [ "$1" = FAIL ]; then failed=1; fi; }

ssh_base=(ssh -F /dev/null -p "$port" -i "$key" -o IdentitiesOnly=yes -o IdentityAgent=none
	-o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null
	-o ConnectTimeout=15 -o ServerAliveInterval=5 -o ServerAliveCountMax=3)
remote() { "${ssh_base[@]}" -o UserKnownHostsFile="$known" "$user@$host" "$@"; }

# A web server on this machine's loopback, answering with a value made now.
secret="ivaldi-$RANDOM$RANDOM$RANDOM"
mkdir "$work/www" && printf '%s' "$secret" >"$work/www/index.html"
python3 -I -u -m http.server 0 --bind 127.0.0.1 --directory "$work/www" >"$work/web.log" 2>&1 &
web=$!
webport=''
for _ in $(seq 50); do
	webport=$(sed -n 's/.* port \([0-9]*\).*/\1/p' "$work/web.log" | head -1)
	[ -n "$webport" ] && break
	sleep 0.1
done
[ -n "$webport" ] || { echo "the local web server did not start"; exit 2; }

if remote true 2>"$work/err"; then result PASS "connects with the sandbox's key and the pinned host key"
else result FAIL "connects: $(tail -1 "$work/err")"; exit 1; fi

# The pin must matter: with no known key, the same connection must be refused.
if "${ssh_base[@]}" -o UserKnownHostsFile=/dev/null "$user@$host" true 2>"$work/err"; then
	result FAIL "accepted a host key that was not pinned"
elif grep -q 'Host key verification failed' "$work/err"; then result PASS "refuses a host key that is not pinned"
else result FAIL "host key check: $(tail -1 "$work/err")"; fi

rport=''
# open <port>: 0 lets the sandbox choose, as the worker does first.
open() {
	: >"$work/tunnel.log"
	"${ssh_base[@]}" -o UserKnownHostsFile="$known" -o ExitOnForwardFailure=yes \
		-R "127.0.0.1:$1:127.0.0.1:$webport" "$user@$host" 'echo ready; exec sleep 600' \
		>"$work/tunnel.log" 2>&1 &
	tunnel=$!
	for _ in $(seq 200); do
		grep -q '^ready' "$work/tunnel.log" && break
		kill -0 "$tunnel" 2>/dev/null || break
		sleep 0.1
	done
	grep -q '^ready' "$work/tunnel.log" || return 1
	[ "$1" != 0 ] && { rport=$1; return 0; }
	rport=$(sed -n 's/.*Allocated port \([0-9]*\).*/\1/p' "$work/tunnel.log" | head -1)
	[ -n "$rport" ]
}
fetch() { [ "$(remote "curl -sS --noproxy '*' -m 15 http://127.0.0.1:$rport/" 2>"$work/err")" = "$secret" ]; }

if open 0; then
	result PASS "opens a reverse tunnel (sandbox port $rport)"
	if fetch; then result PASS "the sandbox fetches through the tunnel"
	else result FAIL "fetch through the tunnel: $(tail -1 "$work/err")"; fi
else
	result FAIL "opens a reverse tunnel: $(tail -1 "$work/tunnel.log")"
fi

# Reach the internet directly: by name, by address, and over plain TCP and UDP.
# Each probe prints its own answer, so a dropped SSH connection is no pass.
blocked() {
	local answer
	answer=$(remote "command -v bash >/dev/null && command -v ${3:-bash} >/dev/null || { echo missing; exit; }; if $2 >/dev/null 2>&1; then echo reached; else echo blocked; fi" 2>/dev/null)
	case $answer in
	blocked) result PASS "blocked: $1" ;;
	reached) result FAIL "NOT blocked: $1" ;;
	missing) result FAIL "not tested, the sandbox lacks ${3:-bash}: $1" ;;
	*) result FAIL "not tested, no answer from the sandbox: $1" ;;
	esac
}
blocked "https://example.com" "curl -k --noproxy '*' -m 10 https://example.com" curl
blocked "https://1.1.1.1 (no DNS)" "curl -k --noproxy '*' -m 10 https://1.1.1.1" curl
blocked "TCP to github.com:22" "timeout 10 bash -c '</dev/tcp/github.com/22'" timeout
blocked "DNS lookup of example.com" "timeout 10 getent ahosts example.com" getent
blocked "UDP DNS query to 1.1.1.1:53" "timeout 10 bash -c 'exec 3<>/dev/udp/1.1.1.1/53; printf \"\\x12\\x34\\x01\\x00\\x00\\x01\\x00\\x00\\x00\\x00\\x00\\x00\\x07example\\x03com\\x00\\x00\\x01\\x00\\x01\" >&3; head -c 1 <&3 | grep -q .'" timeout
blocked "metadata address 169.254.169.254" "curl --noproxy '*' -m 5 http://169.254.169.254/" curl

if [ -n "$rport" ]; then
	# Drop it without a goodbye, then ask for the same port, as the worker does.
	kill -9 "$tunnel" 2>/dev/null; wait "$tunnel" 2>/dev/null
	first=$rport start=$SECONDS again=no
	for _ in $(seq 20); do
		if open "$first"; then again=yes; break; fi
		kill "$tunnel" 2>/dev/null; sleep 3
	done
	if [ $again = yes ] && fetch; then result PASS "reconnects on the same port after $((SECONDS - start))s, and the tunnel works"
	else result FAIL "reconnects on port $first: $(tail -1 "$work/tunnel.log")"; fi
fi
exit $failed
