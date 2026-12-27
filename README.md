# brig

Persistent, terminal-only microVMs for code you don't trust, one per repository.

brig wraps [Firecracker](https://github.com/firecracker-microvm/firecracker) and its jailer. Each
repository gets its own small Linux VM that you can leave and come back to, with Neovim, lazygit and
Claude Code inside, and without access to your files or your local network.

**Status:** in design. There is nothing to run yet.

brig is a personal tool, built for one x86_64 Arch Linux laptop. The code is public to be read, not
supported for other setups.

## License

[Apache-2.0](LICENSE)
