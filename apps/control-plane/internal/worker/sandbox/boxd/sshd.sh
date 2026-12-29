# Runs as root in a new sandbox, with the Session's public key as $1 and the
# port as $2. It closes boxd's own way in to the Session, starts an SSH server
# that outlives this command, and prints the host key it made. Running it again
# replaces both.
set -eu
umask 022
# boxd gives this token to root's commands. Nothing started here needs it.
unset BOXD_IDENTITY
[ "$(id -u)" = 0 ] || { echo "the sandbox's commands do not run as root" >&2; exit 1; }
[ -x /usr/sbin/sshd ] || { echo "the base has no /usr/sbin/sshd" >&2; exit 1; }
id sandbox >/dev/null 2>&1 || { echo "the base has no user named sandbox" >&2; exit 1; }

# With root, the Session could undo what follows.
if runuser -u sandbox -- sudo -n true >/dev/null 2>&1; then
	echo "the base lets the user sandbox run sudo without a password" >&2; exit 1
fi

# boxd runs commands as root for anyone in the machine who connects to this
# port, so only root may. The kernel's command line names the port.
exec_port=$(sed -n 's/.*boxd_exec_port=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)
exec_port=${exec_port:-57073}
command -v nft >/dev/null || { echo "the base has no nft, which closes boxd's exec port to the Session" >&2; exit 1; }
nft -f - <<EOF
table inet ivaldi_guard
delete table inet ivaldi_guard
table inet ivaldi_guard {
	chain output {
		type filter hook output priority 0; policy accept;
		tcp dport $exec_port meta skuid != 0 drop
	}
}
EOF
if runuser -u sandbox -- timeout 1 bash -c "</dev/tcp/127.0.0.1/$exec_port" 2>/dev/null; then
	echo "the user sandbox can still connect to boxd's exec port" >&2; exit 1
fi

# Without PAM, sshd refuses a locked account. This one still has no password.
usermod -p '*' sandbox

# A snapshot may hold the server and keys of the machine it was made from.
dir=/etc/ivaldi-ssh
[ ! -s "$dir/sshd.pid" ] || kill "$(cat "$dir/sshd.pid")" 2>/dev/null || true
rm -rf "$dir"
mkdir -m 755 "$dir"
mkdir -p /run/sshd
printf '%s\n' "$1" >"$dir/authorized_keys"
ssh-keygen -q -t ed25519 -N '' -f "$dir/host_key"

# ClientAlive ends a connection whose worker is gone, which frees the tunnel's
# port for the worker's next one.
# It puts itself in the background, in a session of its own.
/usr/sbin/sshd -f /dev/null -h "$dir/host_key" -E /var/log/ivaldi-sshd.log \
	-o Port="$2" -o PidFile="$dir/sshd.pid" -o AuthorizedKeysFile="$dir/authorized_keys" \
	-o UsePAM=no -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no \
	-o AllowUsers=sandbox -o PermitRootLogin=no \
	-o AllowTcpForwarding=yes -o GatewayPorts=no -o PermitOpen='127.0.0.1:*' \
	-o ClientAliveInterval=15 -o ClientAliveCountMax=3 </dev/null >/dev/null 2>&1 || true

for _ in 1 2 3 4 5 6 7 8 9 10; do
	if [ -s "$dir/sshd.pid" ]; then cat "$dir/host_key.pub"; exit 0; fi
	sleep 0.5
done
echo "sshd did not start: $(tail -n 3 /var/log/ivaldi-sshd.log)" >&2
exit 1
