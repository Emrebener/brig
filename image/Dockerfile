# The base image that every VM shares, read-only. brig packs it into one
# squashfs file; it never runs as a container.
#
# The words "brig-image" do nothing but show in Docker's build cache, where brig
# finds its own steps by them and deletes them. They have to be in every step:
# Docker keeps a step as long as one that is built on it is there. RUN has them
# from SHELL, and the other steps from the name of the stage, which Docker only
# shows if there is a second one.
FROM scratch AS brig-image-unused
FROM archlinux:base AS brig-image-base
SHELL ["/usr/bin/env", "brig-image=1", "/bin/sh", "-c"]

RUN pacman -Syu --noconfirm --needed \
		base-devel git openssh sudo tmux neovim lazygit ripgrep fd jq less unzip \
		nodejs npm pnpm python uv go \
		chrony kitty-terminfo \
	&& rm -rf /var/cache/pacman/pkg/* /var/lib/pacman/sync/*

COPY rootfs/ /
RUN chmod 755 /usr/lib/brig/* \
	&& mkdir -p /overlay /newroot \
	&& useradd --create-home --uid 1000 --shell /bin/bash dev \
	&& echo 'dev ALL=(ALL:ALL) NOPASSWD: ALL' > /etc/sudoers.d/dev && chmod 440 /etc/sudoers.d/dev \
	&& echo 'LANG=C.UTF-8' > /etc/locale.conf \
	# brig opens a shell over vsock, where systemd starts SSH by itself. The
	# network is set up by the kernel. /tmp stays on the disk: as a tmpfs it
	# would take the host's memory.
	&& systemctl disable sshd.service systemd-networkd.service systemd-resolved.service systemd-timesyncd.service \
	&& systemctl mask sshdgenkeys.service systemd-firstboot.service tmp.mount getty@tty1.service console-getty.service serial-getty@ttyS0.service \
	&& systemctl enable chronyd.service brig-idle.timer brig-prune-claude.service

USER dev
ENV HOME=/home/dev PATH=/home/dev/.local/bin:/usr/local/bin:/usr/bin LANG=C.UTF-8
# The installer also makes up an ID for this computer. Each VM should have one of
# its own.
RUN curl -fsSL https://claude.ai/install.sh | bash && claude --version && rm -rf ~/.claude ~/.claude.json*

# What the config lists, from the home folder.
COPY --chown=dev:dev home/ /home/dev/
COPY --chown=dev:dev nvim-setup.lua /tmp/nvim-setup.lua
# Twice, because some plugins only set themselves up once their tools are there.
# Go makes its downloads read-only, even for their owner.
RUN if [ -d ~/.config/nvim ]; then \
		export GOFLAGS=-p=2; \
		nvim --headless -c 'luafile /tmp/nvim-setup.lua' && nvim --headless -c 'luafile /tmp/nvim-setup.lua'; \
	fi \
	&& mkdir -p ~/go && chmod -R u+w ~/go \
	&& rm -rf /tmp/nvim-setup.lua ~/.cache ~/.npm ~/go

USER root
# The marks tell systemd that nothing here is new, which saves work at the
# first boot of each VM.
RUN rm -rf /etc/ssh/ssh_host_* /var/log/* /tmp/* \
	&& chmod 700 /home/dev \
	&& touch /etc/.updated /var/.updated
