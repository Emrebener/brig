export PATH="$HOME/.local/bin:$PATH" EDITOR=nvim
# SSH passes TERM on, but not that the terminal has all colours.
case $TERM in xterm-kitty | xterm-ghostty | *-direct) export COLORTERM=truecolor ;; esac
