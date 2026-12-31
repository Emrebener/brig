# The guest kernel: a long-term release from kernel.org, with the config that
# Firecracker tests its guests with, and what brig needs on top.
#
# For the words "brig-image" see image/Dockerfile.
FROM archlinux:base-devel AS brig-image-kernel
SHELL ["/usr/bin/env", "brig-image=1", "/bin/sh", "-c"]
RUN pacman -Syu --noconfirm --needed bc cpio libelf openssl python xz

ARG KERNEL=6.18.71
ADD --checksum=sha256:d11c81147c62c5e79497a5b21c53e157cc76ffca768b677f52d8433664896536 \
	https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-${KERNEL}.tar.xz /linux.tar.xz
ADD --checksum=sha256:ba22401a0c7292a4c024ebcd10a562d4a1f1bfd2faed671406d3b159c0cf5215 \
	https://raw.githubusercontent.com/firecracker-microvm/firecracker/v1.19.0/resources/guest_configs/microvm-kernel-ci-x86_64-6.18.config /firecracker.config
COPY brig.config /brig.config

# Four jobs, so that a build fits beside other work in memory. olddefconfig
# drops an option it does not know without a word, hence the check.
RUN mkdir /linux && tar xJf /linux.tar.xz -C /linux --strip-components=1 \
	&& cd /linux && cat /firecracker.config /brig.config > .config && make olddefconfig \
	&& grep -v '^#' /brig.config | while read -r option; do \
		grep -qxF "$option" .config || { echo "$option is not in the final config"; exit 1; }; done \
	&& make -j4 vmlinux && mv vmlinux / && cd / && rm -rf /linux

FROM scratch AS brig-image-result
COPY --from=brig-image-kernel /vmlinux /vmlinux
