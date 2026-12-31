# brig

A small Linux VM for each repository you don't trust. Leave it, come back to it, and work in it with Neovim, lazygit
and Claude Code.

```
$ brig new https://github.com/someone/sketchy-repo
Creating sketchy-repo (4 CPUs, up to 2 GB of memory, up to 20 GB of disk)
Cloning into '/home/dev/sketchy-repo'...
[dev@sketchy-repo sketchy-repo]$ npm install     # whatever that runs, it runs in here

$ brig ls
NAME          STATE    MEMORY  DISK    LAST ENTERED
sketchy-repo  running  410 MB  180 MB  just now
old-thing     stopped  -       1.2 GB  12 days ago
```

brig wraps [Firecracker](https://github.com/firecracker-microvm/firecracker), the VMs behind AWS Lambda, and its
jailer. Firecracker is made for VMs that live for seconds. brig makes ones that you keep: with a disk that stays, a
shell that needs no network, and little use of a laptop's memory.

## What a VM can do

- Reach the internet. **Not** your files, your computer, your local network, or your VPN's network. Other VMs have no
  address that it could reach.
- Fill its own disk and use its own memory, up to a limit.
- If it breaks out of the VM, it is locked in once more: as a user without rights, in a folder with only its own files,
  and with no more of a network than before.

Every one of these claims has a test, and [the threat model](docs/threat-model.md) says which. It also says what
brig does **not** protect: above all, what you put into a VM yourself, such as a login.

## Numbers

| | |
|---|---|
| A new VM, to its first prompt | 3.8 s |
| Its disk | 8 MB |
| Memory, idle | 215 MB |
| From stopped to a prompt | 3.4 s |
| Into a running VM | 0.3 s |
| Memory, after an `npm install` of React, webpack, ESLint, Jest and TypeScript | 867 MB |
| Memory, with Claude Code open too, before its login | 924 MB |
| Memory, two minutes after all of it is closed | 588 MB |

On an AMD Ryzen 7 6800H, Linux 7.3.11 and Firecracker 1.19.0, by [`test/measure`](test/measure/main.go). Starting and
entering are the median of five runs, the rest is one. Memory is what the VM holds on the host, without the host's
own cache of its files. The base image is 941 MB, once for all VMs.

## Commands

| | |
|---|---|
| `brig new URL` | make a VM, clone the repository in it, open a shell |
| `brig enter NAME` | start it if needed, and open a shell. `-L 3000` makes its port 3000 reachable here. |
| `brig cp SRC DST` | copy files; one side is `NAME:PATH` |
| `brig ls`, `stop`, `rm` | |
| `brig build` | build the base image again, with new versions of everything |
| `brig doctor` | say what is wrong with this computer, and how to fix it |

## Set-up

brig is a personal tool, for one Arch Linux laptop with an x86-64 CPU. The code is public to be read. It may well run
on yours, but nobody promises that.

```
sudo pacman -S --needed go docker docker-buildx passt nftables openssh
make build          # needs Go 1.27
./brig setup        # says what it installs, then asks for your password
./brig build        # about 10 minutes
```

`~/.config/brig/config.yaml` is optional:

```yaml
cpus: 4
memory: 2G
disk: 20G
idle_minutes: 15          # 0 is never
dns: 9.9.9.9
image:
  copy:                   # from your home folder into every VM
    - ~/.config/nvim
  dockerfile: ~/my.Dockerfile   # instead of image/Dockerfile
```

A Dockerfile of your own has to keep what [the one here](image/Dockerfile) sets up: the files in `rootfs/`, the user
`dev`, and the words `brig-image`, by which brig cleans up after a build.

brig clones with plain `git clone`. For submodules or Git LFS, run their commands in the VM.

## How it works

[docs/architecture.md](docs/architecture.md) has the whole path, and the reasons for what looks odd.

## License

[Apache-2.0](LICENSE)
