#!/usr/bin/env bash
set -euo pipefail
sudo apt-get update -qq
sudo apt-get install -y --no-install-recommends htop tree fd-find
echo "Installed dev-extras (htop, tree, fdfind)"
