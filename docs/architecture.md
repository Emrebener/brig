# How brig works

```
 you ── brig ── ssh ────────────────────────────────────────┐
          │                                                 │ vsock
          └─ sudo ─ brig-helper ─ systemd                   │
                                    │                       │
                 ┌─ network namespace ──────────────────┐   │
                 │  pasta ── firewall rules ── tap0 ─┐  │   │
                 │                                   │  │   │
                 │                       Firecracker ┴─ guest
                 │                        (jailed)      │
                 └──────────────────────────────────────┘
```

| Program | Runs as | Does |
|---|---|---|
| `brig` | you | Commands, settings, image builds, SSH |
| `brig-helper` | root, for a moment | Everything that needs root. About 1,500 lines, with only Go's standard library and `golang.org/x/sys`. |
| `brig-net@NAME` | the user `brig-net` | pasta, which carries the VM's connections |
| `brig-vm@NAME` | a user for this VM only | Firecracker |

There is no daemon. systemd starts the last two, limits them, and cleans up after them.

## The path of `brig enter`

1. `brig` asks the helper to start the VM. The helper sets its memory and CPU limits and starts `brig-vm@NAME`,
   which needs `brig-net@NAME`.
2. **The network.** pasta makes a network namespace of its own. The helper gives that a name under `/run/brig`, loads
   the firewall rules in it, and adds the device `tap0` last. So the guest never has a network without rules.
3. **The jail.** The helper makes a folder with the kernel, the base image and the VM's disk in it, as hard links,
   and turns into Firecracker's jailer. The jailer locks itself in and turns into Firecracker.
4. **The guest** boots from the read-only base image and lays its own disk over it, so that everything it changes
   lands on its disk.
5. **The shell.** The helper connects to the guest's SSH server through a socket in the jail, hands the open
   connection to `ssh`, and ends.

## Why it is like that

**pasta, and not a bridge with NAT.** The usual set-up for Firecracker changes the host's firewall and routes. On a
laptop those already belong to firewalld, Docker, Tailscale and a VPN, and a mistake there breaks the laptop's own
network. pasta makes ordinary connections from the host instead. So a VM also follows the VPN without any help.

**pasta makes the namespace, and root joins it.** The other way round fails: as a user without rights, pasta cannot
enter a namespace that belongs to root.

**The helper gives the namespace its name from outside of its own unit.** systemd shows every command of a unit with
`PrivateTmp` or `ProtectSystem` its own view of the file system, also a command with a `+` in front. A mount that is
made in there is seen by no VM. So for that one step the helper enters the view of the computer itself.

**Firecracker's own release, and not the distribution's package.** The jailer needs a static program. Arch links its
package against glibc.

**A disk per VM over one shared image.** An image has about 1 GB, and a new VM takes about 5 MB. A VM stays on the
image that it was made with, since a changed image under a used disk is not safe.

**Docker's data does not go through that layer.** Docker makes overlays of its own, and Linux does not lay those over
another one. In a VM, `/var/lib/docker` is on the disk directly.

**The disk is filled while it is formatted** (`mkfs.ext4 -d`). A VM needs its name and keys on its disk. To mount
the disk for that would later mean to mount what an attacker wrote.

**`cache_type: Writeback`.** By default Firecracker ignores it when the guest asks for its data to be safe on the disk.
That suits VMs that live for seconds. These are meant to last.

**SSH over vsock.** It needs no network, so it works while the guest's is broken, and the guest needs no way to the
host.

**The helper passes a socket, and not data.** `ssh` can take an open connection from its proxy command. So no
root process stays between the two, and the socket in the jail is open to nobody else.

**Memory.** The guest reports memory that it no longer uses, and Firecracker gives it back. Files that were read stay
in the guest's cache, so the guest drops that a minute after the last session has ended, and the whole VM stops
after 15.

**A keyboard in the kernel.** Firecracker asks a guest to shut down by pressing Ctrl+Alt+Del. Its own kernel config
has no driver for that keyboard, so brig adds it.
