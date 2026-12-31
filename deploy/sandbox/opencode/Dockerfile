# What a Session's sandbox starts from for OpenCode or Claude Code
# (docs/design/sessions.md). A sandbox provider boots it as a VM and lets the
# worker in over SSH as the user `sandbox`.
#
#   docker build --target claude-code -t ivaldi-sandbox-claude-code deploy/sandbox/opencode
#   docker build -t ivaldi-sandbox-opencode deploy/sandbox/opencode
#
# It holds no language toolchains. Add a project's own in an image built FROM
# this one, or in its Sandbox Profile's setup commands.
FROM ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd AS base

RUN apt-get update \
	&& DEBIAN_FRONTEND=noninteractive apt-get upgrade -y \
	&& DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
		build-essential \
		ca-certificates \
		curl \
		git \
		jq \
		less \
		nftables \
		openssh-client \
		openssh-server \
		procps \
		python3 \
		ripgrep \
		systemd \
		unzip \
		wget \
		xz-utils \
	&& rm -rf /var/lib/apt/lists/* \
	# Installing the server made host keys, which every sandbox would share. The
	# provider starts a server of its own, so systemd must not start this one.
	# Without tmp.mount, systemd leaves /tmp on disk rather than in memory.
	&& rm -f /etc/ssh/ssh_host_* \
	&& systemctl mask ssh.service ssh.socket tmp.mount

FROM base AS opencode-bin

# The one version that the worker's adapter accepts: Version in
# apps/control-plane/internal/worker/opencode. The checksum is npm's.
ARG OPENCODE_VERSION=2.6.7
ARG OPENCODE_SHA512=132c7d834131926d44ba408bf0558e4b00557ee3713941c1273fe1b098e2ce38fea010fceaeb577c9f1cb3db9c1a827ebe2a6965edd47ea1526904bafb7f5198

# "baseline" also runs on processors without AVX2.
RUN curl -fsSL --retry 5 -o /tmp/opencode.tgz \
		"https://registry.npmjs.org/@opencode/cli-linux-x64-baseline/-/cli-linux-x64-baseline-${OPENCODE_VERSION}.tgz" \
	&& echo "${OPENCODE_SHA512}  /tmp/opencode.tgz" | sha512sum --check \
	&& tar -xzf /tmp/opencode.tgz -C /tmp --no-same-owner package/bin/opencode

FROM base AS claude-bin
ARG CLAUDE_VERSION=2.1.358
ARG CLAUDE_SHA512=849ceaecafa85b02d901ee95969080be4d961376502b26f34af7811376bef550f920240792873e279c2ed5a89a6c9b9369f308987112f62f4241823a2df17528
RUN curl -fsSL --retry 5 -o /tmp/claude.tgz \
        "https://registry.npmjs.org/@anthropic-ai/claude-code-linux-x64/-/claude-code-linux-x64-${CLAUDE_VERSION}.tgz" \
    && echo "${CLAUDE_SHA512}  /tmp/claude.tgz" | sha512sum --check \
    && tar -xzf /tmp/claude.tgz -C /tmp --no-same-owner package/claude package/LICENSE.md

FROM base AS login

# The user has no password and no sudo.
RUN usermod --login sandbox --home /home/sandbox --move-home --groups '' ubuntu \
	&& groupmod --new-name sandbox ubuntu

# The user that exe.dev's SSH proxy signs in as.
LABEL exe.dev/login-user=sandbox

# A VM needs a first process that keeps running. Without one, boxd ends what a
# command started as soon as the command returns, the SSH server included.
CMD ["/usr/lib/systemd/systemd"]

FROM login AS claude-code
COPY --from=claude-bin /tmp/package/LICENSE.md /usr/local/share/doc/claude/LICENSE.md
COPY --from=claude-bin --chmod=755 /tmp/package/claude /usr/local/bin/claude

FROM login AS opencode
COPY --from=opencode-bin --chmod=755 /tmp/package/bin/opencode /usr/local/bin/opencode
