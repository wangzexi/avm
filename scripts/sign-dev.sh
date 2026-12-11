#!/bin/zsh
set -eu
bundle=$("${0:A:h}/build-go-vm.sh")
print -r -- "$bundle/Contents/MacOS/avm-vm-go"
