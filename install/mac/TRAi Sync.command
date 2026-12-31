#!/bin/sh
# Opens in Terminal: shows the TRAi Sync commands, then leaves a normal prompt.
PATH="$HOME/.local/bin:$PATH"
export PATH
cd "$HOME"
clear
trai-sync help
exec "${SHELL:-/bin/zsh}" -l
