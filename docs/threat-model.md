# Threat model

brig is for code you want to run and do not trust: a repository from a stranger, with its install scripts, its
build, its tests, and whatever an AI agent does with it.

**The attacker** is any program in the VM, as root.

Each claim below has a test, named in the last column. Those in [`test/integration`](../test/integration) run against
real VMs; the ones that begin with `TestRoot` need root, to look from outside. `TestWhatAVMCanReach` tries the
firewall rules on a small network of its own, in which every address answers unless the rules stop it.

## What brig defends

| Claim | How | Test |
|---|---|---|
| A guest cannot read or change files of the host. | It is a VM with a kernel of its own. No folder is shared. | `TestRootTheJailIsLocked` |
| A guest cannot change what other VMs run. | The shared image is opened read-only and belongs to root. | `TestTheSharedImageCannotBeChanged` |
| A guest reaches the public internet and nothing else: not the host, its Docker containers, the local network, or a VPN such as Tailscale. Other VMs have no address that it could reach. | Firewall rules in the VM's own network namespace, outside the guest. | `TestAGuestReachesTheInternetAndNothingElse`, `TestWhatAVMCanReach` |
| IPv6 does not lead around that. | It is refused. | `TestAGuestHasNoIPv6` |
| A guest learns no names of private networks. | It asks a public DNS server, not the host's. | `TestNamesAreLookedUpInPublic` |
| A guest cannot use the host's virtualization. | The CPU feature is hidden. | `TestAGuestCannotRunVMs` |
| A guest cannot fill the host's log or memory. | The console has a small journal of its own, and systemd limits the VM. | `TestAFloodedConsoleStaysInItsOwnSmallJournal`, `TestAGuestStaysWithinItsMemory` |
| Whatever ends a VM, nothing is left running, and its files are still there. | systemd runs the clean-up however the VM ends. | `TestRootNothingIsLeftAfterAKill`, `TestRootAKillAtAnyMomentIsHarmless`, `TestRootAVMStartsAfterAPowerCut` |
| A removed VM is gone. | Every link to its disk is deleted. | `TestRootRemoveLeavesNoDisk` |

## If the guest breaks out of the VM

Then it is in the Firecracker process. Firecracker's jailer has locked that in before the VM started:

- It runs as a user that exists for this VM only, without capabilities, and cannot get any.
- Its root folder holds the VM's own files and nothing else.
- Its network namespace is the VM's, so it has no more of a network than its guest. It can still send through the VM's
  network device, and the same rules decide about that. It can open no connections of its own.
- It is in a PID namespace of its own, and a filter limits which system calls it can make.

`TestRootTheJailIsLocked` looks at each of these. The next wall is the host's kernel.

brig's part that runs as root, `brig-helper`, expects such an attacker. It takes names and one checked document, but
no paths. It follows no links inside a jail (the unit test `TestDialIsNotLedOutOfTheJail`), and it never mounts,
checks or repairs a VM's disk, because the guest decides what is on it.

## What brig does not defend

- **What you put into a VM.** If you log in to Claude Code or GitHub in a VM, the code in it can take that login. The
  same goes for anything your config copies into the image: every VM can read it.
- **What the code sends out.** It can reach the whole public internet.
- **What you copy in.** `brig cp` refuses a folder with links that lead out of it, since those would bring along files
  that you did not name. It cannot know what is in the files themselves.
- **What you take back.** A file that you copy out, or a commit that you push from the VM and then run elsewhere, is
  as dangerous as before.
- **What the guest prints.** Your terminal carries out its escape sequences. With some terminals they can change the
  clipboard, so look before you paste.
- **Bugs in the host's kernel, in KVM, and in the CPU,** side channels included.
- **Some routers.** A home router may show its admin page on its own public address, also to those inside. brig
  cannot tell that address from the rest of the internet.
- **A network that you join later.** On networks that give everyone a public address, the rules cover the ones the
  host is in when the VM starts. Restart the VM after you change to such a network.
- **The host's disk, after a break-out.** A guest cannot take more than its disk's limit. The Firecracker process could
  write other files into its jail.
- **Someone who already has your account on the host.**
